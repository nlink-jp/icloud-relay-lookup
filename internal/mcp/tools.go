package mcp

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nlink-jp/mcptool"

	"github.com/nlink-jp/icloud-relay-lookup/internal/engine"
)

// usageMarkdown is the operating manual returned by the get_usage tool. Its
// coherence with the real tools/results is pinned by usage_test.go.
//
//go:embed usage.md
var usageMarkdown string

// Instructions is the hint a client receives when it opens the server (the
// MCP `instructions` field, in initialize or server/discover) that makes
// get_usage discoverable and steers clients away from common errors.
const Instructions = "icloud-relay-lookup reports whether an IP address is an Apple iCloud Private Relay egress IP, " +
	"fully offline from a locally cached copy of Apple's published list. " +
	"Call cache_status first; if there is no list, call update_list (no credentials needed). " +
	"An IP is a Private Relay egress when is_private_relay is true; country/region/city are the geo hints Apple " +
	"publishes for that egress range. Call get_usage for the full tool reference and error-recovery table."

// obj builds a tool's input schema. Every schema goes through here so that
// org ADR-021 §10's `additionalProperties: false` is set once instead of being
// remembered per tool — the next tool added gets the closed schema for free.
func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// toolsList returns the advertised tool set with JSON Schema for each input.
func toolsList() []map[string]any {
	strArray := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	return []map[string]any{
		{
			"name":        "get_usage",
			"description": "Return this server's operating manual (markdown): the tools, the offline list lifecycle, and the error-recovery table. Call it once before first use.",
			"inputSchema": obj(map[string]any{}),
		},
		{
			"name":        "check_ip",
			"description": "Report whether one or more IP addresses are Apple iCloud Private Relay egress IPs, answered offline from the cached list. Returns is_private_relay per address, plus the matched prefix and geo hints (country / region / city) on a hit.",
			"inputSchema": obj(map[string]any{
				"ip":  map[string]any{"type": "string", "description": "A single IPv4 or IPv6 address."},
				"ips": strArray,
			}),
		},
		{
			"name":        "update_list",
			"description": "Revalidate/download Apple's egress IP ranges list and rebuild the local store. Uses an ETag conditional GET, so an unchanged list is nearly free. No credentials required.",
			"inputSchema": obj(map[string]any{}),
		},
		{
			"name":        "cache_status",
			"description": "Report the cached list's fetch time, range counts (v4/v6), ETag, source, and whether it is stale.",
			"inputSchema": obj(map[string]any{}),
		},
	}
}

// register adds every tool of toolsList to ms, in order, each with its
// arguments decoded by mcptool before the handler runs (ADR-0002).
func (s *server) register(ms *mcptool.Server) error {
	handlers := map[string]func(t mcptool.Tool) error{
		"get_usage": func(t mcptool.Tool) error {
			return mcptool.AddNoArgs(ms, t, func(context.Context) (any, error) { return mcptool.Text(usageMarkdown), nil })
		},
		"check_ip":    func(t mcptool.Tool) error { return mcptool.Add(ms, t, s.toolCheckIP) },
		"update_list": func(t mcptool.Tool) error { return mcptool.AddNoArgs(ms, t, s.toolUpdate) },
		"cache_status": func(t mcptool.Tool) error {
			return mcptool.AddNoArgs(ms, t, func(context.Context) (any, error) { return s.toolStatus() })
		},
	}
	for _, def := range toolsList() {
		name, _ := def["name"].(string)
		desc, _ := def["description"].(string)
		schema, err := json.Marshal(def["inputSchema"])
		if err != nil {
			return fmt.Errorf("tool %s: %w", name, err)
		}
		add, ok := handlers[name]
		if !ok {
			return fmt.Errorf("tool %s has no handler", name)
		}
		if err := add(mcptool.Tool{Name: name, Description: desc, InputSchema: schema}); err != nil {
			return fmt.Errorf("tool %s: %w", name, err)
		}
	}
	return nil
}

// checkEntry is the per-address result of check_ip.
type checkEntry struct {
	Input          string `json:"input"`
	IsPrivateRelay bool   `json:"is_private_relay"`
	Error          string `json:"error,omitempty"`
	Prefix         string `json:"prefix,omitempty"`
	Country        string `json:"country,omitempty"`
	Region         string `json:"region,omitempty"`
	City           string `json:"city,omitempty"`
}

// checkIPArgs are check_ip's arguments; their names are its schema's.
type checkIPArgs struct {
	IP  string   `json:"ip"`
	IPs []string `json:"ips"`
}

func (s *server) toolCheckIP(_ context.Context, a checkIPArgs) (any, error) {
	inputs := a.IPs
	if a.IP != "" {
		inputs = append([]string{a.IP}, inputs...)
	}
	if len(inputs) == 0 {
		return nil, mcptool.NewError(mcptool.CodeMissingArgument, "provide 'ip' (string) or 'ips' (array of strings)").With("one_of", []string{"ip", "ips"})
	}
	list, err := s.load()
	if err != nil {
		return nil, listError(err)
	}
	entries := make([]checkEntry, 0, len(inputs))
	for _, in := range inputs {
		r, lerr := engine.Lookup(list, in)
		if lerr != nil {
			entries = append(entries, checkEntry{Input: in, Error: "invalid address"})
			continue
		}
		ce := checkEntry{Input: in, IsPrivateRelay: r.IsRelay}
		if r.IsRelay {
			ce.Prefix = r.Entry.Prefix.String()
			ce.Country = r.Entry.Country
			ce.Region = r.Entry.Region
			ce.City = r.Entry.City
		}
		entries = append(entries, ce)
	}
	return entries, nil
}

func (s *server) toolUpdate(ctx context.Context) (any, error) {
	res, err := s.e.Update(ctx)
	if err != nil {
		return nil, mcptool.NewError(CodeUpdateFailed, "update failed: "+err.Error())
	}
	out := map[string]any{
		"updated":      true,
		"not_modified": res.NotModified,
		"fetched":      res.Fetched,
		"ranges":       res.Count,
		"v4":           res.V4Count,
		"v6":           res.V6Count,
		"skipped":      res.Skipped,
		"path":         s.e.Cfg.CSVPath(),
	}
	if res.ETag != "" {
		out["etag"] = res.ETag
	}
	return out, nil
}

func (s *server) toolStatus() (any, error) {
	list, err := s.load()
	if err != nil {
		return nil, listError(err)
	}
	v4, v6 := list.FamilyCounts()
	stale, age := s.e.IsStale(list.Fetched())
	out := map[string]any{
		"fetched":   list.Fetched(),
		"ranges":    list.Len(),
		"v4":        v4,
		"v6":        v6,
		"stale":     stale,
		"age_hours": int(age.Hours()),
		"source":    list.Source(),
		"path":      s.e.Cfg.CSVPath(),
	}
	if list.ETag() != "" {
		out["etag"] = list.ETag()
	}
	return out, nil
}

// listError gives a list load error its code, adding an update hint when no
// list exists yet.
func listError(err error) error {
	if errors.Is(err, engine.ErrNoList) {
		return mcptool.NewError(CodeNoList, err.Error()+"\nCall the update_list tool to download Apple's egress IP list.")
	}
	return mcptool.NewError(CodeListError, err.Error())
}
