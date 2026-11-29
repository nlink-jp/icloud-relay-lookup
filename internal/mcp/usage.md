# icloud-relay-lookup MCP — operating manual

This server reports whether an IP address is an **Apple iCloud Private Relay
egress IP**, answered offline from a locally cached copy of Apple's published
`egress-ip-ranges.csv`. A hit also carries the geo hints Apple publishes for
that egress range (country / ISO region / city) — i.e. roughly where the real
user behind the relay is. All checks are offline; only `update_list` touches
the network. **No credentials are required.**

Call `cache_status` first to confirm a list exists and is fresh. If it does
not exist, call `update_list` (no token needed).

Interpretation note: a Private Relay egress IP means the traffic came through
Apple's relay — the client is very likely a legitimate Apple-ecosystem user
who enabled Private Relay, not a Tor exit or an open proxy. The geo hints
locate the egress range's service area, not the exact user.

## Tools

### `get_usage`
Returns this manual. No arguments.

### `cache_status`
Reports `fetched`, `ranges` (with `v4`/`v6`), `etag`, `stale`, `age_hours`,
`source`, and the store `path`. No arguments. Returns an error result when no
list exists yet.

### `update_list`
Revalidates the local store against Apple's list using an ETag conditional
GET: an unchanged list answers `not_modified:true` and only bumps freshness
(nearly free); a changed list is downloaded (~12MB) and re-indexed. No
arguments, no credentials. The upstream format is unversioned, so a download
that no longer parses is rejected and the previous cache is kept
(`update failed: … format not recognized`).

### `check_ip`
IP → is it an iCloud Private Relay egress IP?
- Arguments: `ip` (string) **or** `ips` (array of strings). At least one required.
- Result: a JSON array, one object per input, each with `input` and
  `is_private_relay`. On a hit, `prefix` (the matched range) and the geo
  hints `country`, `region`, `city` are also present (city may be empty for
  a few thousand upstream rows). Invalid addresses come back with
  `is_private_relay:false` and `error:"invalid address"`.

## The list lifecycle

`update_list` downloads Apple's whole egress list once (~290k ranges) and
stores it locally; every `check_ip` is then an offline longest-prefix match.
Freshness lives inside the store (`fetched`), not the file mtime. Apple
serves the list with `cache-control: max-age=3600`, so the CLI auto-revalidates
past a TTL (1-hour floor) with a conditional GET. `cache_status` reports
`stale:true` once the copy is over 7 days old.

## Arguments are strict

Every tool refuses an argument it does not declare, naming it, and an argument
of the wrong type. Errors are JSON — `{"code": …, "message": …, "details": …}`
— with the argument in `details.argument`: `{"code":"invalid_arguments",
"message":"unknown argument \"ipx\"","details":{"argument":"ipx"}}`.
Nothing runs before the arguments decode, so a rejected call reads no list and
downloads nothing — fix the name or the type and call again. This is the
enforcing half of the closed schemas (org ADR-021 §4); a batch sent under a
misspelt `ips` used to check nothing at all.

## Recovery table

| Symptom (error `code`, or result) | What it means | What to do |
|---|---|---|
| `invalid_arguments` | An argument this tool does not declare (usually a typo), or one of the wrong JSON type (`ip` is a string, `ips` an array of strings); `details.argument` names it | Fix that argument and call again |
| `internal_error` | A failure of the server's own (a result that could not be encoded), not caused by the arguments | Report it; calling again will not help |
| `missing_argument`, `details.one_of` | Neither `ip` nor `ips` was given | Give one of the arguments named |
| `no_list` | The list has not been downloaded | Call `update_list` |
| `list_error` | The store exists but cannot be read | Call `update_list` to rebuild it |
| `update_failed` | `update_list` could not download or rebuild the list; the message says why (`format not recognized`: Apple changed the CSV format) | Retry later; the previous cache still answers. Report a format change / upgrade the tool |
| `check_ip` → `error:"invalid address"` | The input was not a valid IP | Fix the input |
| `is_private_relay:false` (no error) | Address is not a known Private Relay egress | Expected; no action |
| `is_private_relay:true`, empty `city` | Hit on a range without a city hint | Expected; `country`/`region` may still be set |
| `update_list` → `not_modified:true` | Cached copy confirmed current (HTTP 304) | Expected; freshness was bumped |
| `cache_status` → `stale:true` | List older than 7 days | Call `update_list` to refresh |

## Attribution

Data: Apple iCloud Private Relay egress IP ranges
(https://mask-api.icloud.com/egress-ip-ranges.csv). The cached copy is local
and is not redistributed.
