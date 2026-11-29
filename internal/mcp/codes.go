package mcp

// The codes of icloud-relay-lookup's tool errors (ADR-0002), beside mcptool's
// own invalid_arguments, missing_argument and internal_error. usage.md's
// recovery table lists every one; usage_test.go pins that.
const (
	CodeNoList       = "no_list"       // the egress list has not been downloaded
	CodeListError    = "list_error"    // the store exists but cannot be read
	CodeUpdateFailed = "update_failed" // update_list could not fetch or rebuild
)
