package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nlink-jp/mcptool"

	"github.com/nlink-jp/icloud-relay-lookup/internal/apple"
	"github.com/nlink-jp/icloud-relay-lookup/internal/config"
	"github.com/nlink-jp/icloud-relay-lookup/internal/engine"
)

const sampleCSV = `172.224.226.0/27,GB,GB-EN,London,
172.224.226.34/31,GB,GB-EN,Oxford,
2a02:26f7:b000:4000::/64,US,US-AK,Anchorage,
`

type fakeFetcher struct {
	body   string
	etag   string
	notMod bool
	err    error
}

func (f *fakeFetcher) Fetch(_ context.Context, _, etag string) (apple.FetchResult, error) {
	if f.err != nil {
		return apple.FetchResult{}, f.err
	}
	if f.notMod {
		return apple.FetchResult{ETag: etag, NotModified: true}, nil
	}
	return apple.FetchResult{Body: io.NopCloser(strings.NewReader(f.body)), ETag: f.etag}, nil
}

func newEngine(t *testing.T, f apple.Fetcher, preload bool) *engine.Engine {
	t.Helper()
	cfg := &config.Config{
		URL:      "https://example.test/egress.csv",
		StoreDir: t.TempDir(),
		TTL:      time.Hour,
	}
	e := engine.New(cfg, f)
	if preload {
		if _, err := e.Update(context.Background()); err != nil {
			t.Fatalf("preload: %v", err)
		}
	}
	return e
}

func seeded(t *testing.T) *engine.Engine {
	t.Helper()
	return newEngine(t, &fakeFetcher{body: sampleCSV, etag: `"v1"`}, true)
}

func TestToolsOverTheProtocol(t *testing.T) {
	cl := open(t, newEngine(t, &fakeFetcher{}, false))
	if name := cl.Server().Name; name != "icloud-relay-lookup" {
		t.Errorf("serverInfo.name = %q", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	list, err := cl.ListTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range list.Tools {
		names = append(names, tl.Name)
	}
	// The listing keeps toolsList's order (get_usage first).
	if got := strings.Join(names, ","); got != "get_usage,check_ip,update_list,cache_status" {
		t.Errorf("tools = %s", got)
	}
}

func TestCheckIP(t *testing.T) {
	text, isErr := call(t, open(t, seeded(t)), "check_ip", `{"ips":["172.224.226.34","8.8.8.8","bogus"]}`)
	if isErr {
		t.Fatalf("check_ip errored: %s", text)
	}
	var entries []map[string]any
	if err := json.Unmarshal([]byte(text), &entries); err != nil {
		t.Fatalf("result not JSON: %v\n%s", err, text)
	}
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(entries))
	}
	hit := entries[0]
	if hit["is_private_relay"] != true || hit["city"] != "Oxford" || hit["prefix"] != "172.224.226.34/31" {
		t.Errorf("hit = %v", hit)
	}
	if entries[1]["is_private_relay"] != false {
		t.Errorf("miss = %v", entries[1])
	}
	if entries[2]["error"] != "invalid address" {
		t.Errorf("invalid = %v", entries[2])
	}
}

// With no list, check_ip and cache_status are no_list, with today's message
// pointing at update_list (ADR-0002).
func TestNoListIsNoList(t *testing.T) {
	e := newEngine(t, &fakeFetcher{}, false)
	_, loadErr := e.LoadList()
	cl := open(t, e)
	for _, tc := range [][2]string{{"check_ip", `{"ip":"8.8.8.8"}`}, {"cache_status", ``}} {
		e := toolErr(t, cl, tc[0], tc[1])
		if e.Code != CodeNoList || e.Message != loadErr.Error()+"\nCall the update_list tool to download Apple's egress IP list." {
			t.Errorf("%s: %+v, want no_list hinting update_list", tc[0], e)
		}
	}
}

// A store that exists but cannot be read is list_error (ADR-0002).
func TestAnUnreadableStoreIsListError(t *testing.T) {
	e := seeded(t)
	if err := os.WriteFile(e.Cfg.MetaPath(), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, loadErr := e.LoadList()
	cl := open(t, e)
	for _, tc := range [][2]string{{"check_ip", `{"ip":"8.8.8.8"}`}, {"cache_status", ``}} {
		if te := toolErr(t, cl, tc[0], tc[1]); te.Code != CodeListError || te.Message != loadErr.Error() {
			t.Errorf("%s: %+v, want list_error", tc[0], te)
		}
	}
}

func TestUpdateAndCacheStatus(t *testing.T) {
	f := &fakeFetcher{body: sampleCSV, etag: `"v1"`}
	cl := open(t, newEngine(t, f, false))

	text, isErr := call(t, cl, "update_list", `{}`)
	if isErr {
		t.Fatalf("update_list errored: %s", text)
	}
	var upd map[string]any
	_ = json.Unmarshal([]byte(text), &upd)
	if upd["ranges"] != float64(3) || upd["not_modified"] != false {
		t.Errorf("update result = %v", upd)
	}

	text, isErr = call(t, cl, "cache_status", `{}`)
	if isErr {
		t.Fatalf("cache_status errored: %s", text)
	}
	var st map[string]any
	_ = json.Unmarshal([]byte(text), &st)
	if st["ranges"] != float64(3) || st["stale"] != false || st["etag"] != `"v1"` {
		t.Errorf("status = %v", st)
	}

	// 304 revalidation surfaces not_modified.
	f.notMod = true
	text, _ = call(t, cl, "update_list", `{}`)
	_ = json.Unmarshal([]byte(text), &upd)
	if upd["not_modified"] != true {
		t.Errorf("304 update result = %v", upd)
	}
}

// A download that fails is update_failed, with today's message (ADR-0002).
func TestAFailedDownloadIsUpdateFailed(t *testing.T) {
	e := newEngine(t, &fakeFetcher{err: errors.New("network down")}, false)
	te := toolErr(t, open(t, e), "update_list", `{}`)
	// The engine fails the same way again, and says the same thing.
	_, updErr := e.Update(context.Background())
	if te.Code != CodeUpdateFailed || updErr == nil || te.Message != "update failed: "+updErr.Error() {
		t.Errorf("%+v (engine: %v)", te, updErr)
	}
}

func TestListCacheReloadsAfterUpdate(t *testing.T) {
	f := &fakeFetcher{body: sampleCSV, etag: `"v1"`}
	e := newEngine(t, f, true)
	s := &server{e: e}

	l1, err := s.load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if l2, _ := s.load(); l2 != l1 {
		t.Error("unchanged store was reparsed")
	}

	// Rewrite the store with one more row and a newer mtime.
	time.Sleep(10 * time.Millisecond) // ensure a distinct mtime
	f.body = sampleCSV + "104.28.30.0/26,JP,JP-13,Tokyo,\n"
	f.etag = `"v2"`
	if _, err := e.Update(context.Background()); err != nil {
		t.Fatalf("Update: %v", err)
	}
	l3, err := s.load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if l3.Len() != 4 {
		t.Errorf("reloaded list has %d ranges, want 4", l3.Len())
	}
}

// The client that opens the server receives the instructions — the hint that
// points it at get_usage — whichever era it opens in, and get_usage answers
// the manual as plain text.
func TestInitializeInstructionsAndGetUsage(t *testing.T) {
	cl := open(t, newEngine(t, &fakeFetcher{}, false))
	if got := cl.Instructions(); got != Instructions || !strings.Contains(got, "get_usage") {
		t.Errorf("instructions = %q, want the package's Instructions", got)
	}
	if text, isErr := call(t, cl, "get_usage", ""); isErr || text != usageMarkdown {
		t.Errorf("get_usage did not answer the manual (isErr=%v)", isErr)
	}
}

// A call refused for its arguments does nothing: update_list with an unknown
// argument downloads nothing and leaves the store as it was.
func TestARefusedCallDoesNothing(t *testing.T) {
	e := seeded(t)
	before, err := os.ReadFile(e.Cfg.MetaPath())
	if err != nil {
		t.Fatal(err)
	}
	cf := &countingFetcher{}
	e.Fetcher = cf
	if te := toolErr(t, open(t, e), "update_list", `{"force":true}`); te.Code != mcptool.CodeInvalidArguments {
		t.Fatalf("%+v", te)
	}
	after, _ := os.ReadFile(e.Cfg.MetaPath())
	if cf.n != 0 || !bytes.Equal(before, after) {
		t.Errorf("a refused update_list fetched %d times; store changed: %v", cf.n, !bytes.Equal(before, after))
	}
}

// countingFetcher counts the downloads it is asked for.
type countingFetcher struct{ n int }

func (c *countingFetcher) Fetch(ctx context.Context, url, etag string) (apple.FetchResult, error) {
	c.n++
	return (&fakeFetcher{body: sampleCSV, etag: `"v1"`}).Fetch(ctx, url, etag)
}
