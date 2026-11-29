package mcp

import (
	"testing"

	"github.com/nlink-jp/mcptool"
)

// Org ADR-021 §4, now enforced by mcptool (ADR-0002): every tool refuses an
// argument it does not declare, naming it, before it reads the list or
// downloads anything. A batch sent under a misspelt `ips` used to check
// nothing at all.
func TestUnknownArgumentIsRefusedByName(t *testing.T) {
	cases := []struct {
		tool  string
		args  string
		field string
	}{
		{"check_ip", `{"ip":"1.2.3.4","verbose":true}`, "verbose"},
		{"check_ip", `{"ipx":["1.2.3.4"]}`, "ipx"},
		{"update_list", `{"force":true}`, "force"},
		{"cache_status", `{"detail":true}`, "detail"},
		{"get_usage", `{"topic":"lifecycle"}`, "topic"},
		// The schema names are lower case; another case is another name.
		{"check_ip", `{"IP":"1.2.3.4"}`, "IP"},
		{"check_ip", `{"Ips":["1.2.3.4"]}`, "Ips"},
	}
	for _, tc := range cases {
		t.Run(tc.tool+"/"+tc.field, func(t *testing.T) {
			e := toolErr(t, open(t, seeded(t)), tc.tool, tc.args)
			if e.Code != mcptool.CodeInvalidArguments || e.Details["argument"] != tc.field {
				t.Errorf("%s: %+v, want invalid_arguments naming %q", tc.tool, e, tc.field)
			}
		})
	}
}

// A wrong-typed argument is refused as malformed — not answered as if it were
// absent ("provide 'ip'" would be the wrong answer to a call that did provide
// it).
func TestMalformedArgumentsAreRefused(t *testing.T) {
	cases := []struct {
		name, args, argument string
	}{
		{"number for string", `{"ip":8}`, "ip"},
		{"string for array", `{"ips":"1.2.3.4"}`, "ips"},
		{"number in the array", `{"ips":["1.2.3.4",5]}`, "ips"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := toolErr(t, open(t, seeded(t)), "check_ip", tc.args)
			if e.Code != mcptool.CodeInvalidArguments || e.Details["argument"] != tc.argument {
				t.Errorf("%+v, want invalid_arguments naming %q", e, tc.argument)
			}
		})
	}
}

// Neither ip nor ips is a missing one-of argument (ADR-0002; mcptool's
// migration policy §2.2).
func TestAMissingOneOfIsMissingArgument(t *testing.T) {
	cl := open(t, seeded(t))
	for _, args := range []string{`{}`, `{"ip":""}`, `{"ips":[]}`} {
		e := toolErr(t, cl, "check_ip", args)
		got, _ := e.Details["one_of"].([]any)
		if e.Code != mcptool.CodeMissingArgument || len(got) != 2 || got[0] != "ip" || got[1] != "ips" || e.Details["argument"] != nil ||
			e.Message != "provide 'ip' (string) or 'ips' (array of strings)" {
			t.Errorf("%s: %+v", args, e)
		}
	}
}

// An omitted, empty or null arguments object still means none.
func TestOmittedArgumentsStillMeanNone(t *testing.T) {
	cl := open(t, seeded(t))
	for _, args := range []string{``, `{}`, `null`} {
		if text, isErr := call(t, cl, "cache_status", args); isErr {
			t.Errorf("cache_status with arguments %q was refused: %s", args, text)
		}
	}
}
