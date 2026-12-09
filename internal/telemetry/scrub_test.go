//go:build !js

package telemetry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScrubRemovesPrivateValues(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	firefox := filepath.Join(home, "Library", "Application Support", "Firefox", "Profiles", "k3x9.default-release", "cookies.sqlite")
	cases := []struct {
		name   string
		in     string
		want   string
		secret []string // must not survive
	}{
		{
			name:   "home path with spaces",
			in:     "open " + firefox + ": permission denied",
			want:   "open <path>: permission denied",
			secret: []string{home, "Firefox", "k3x9", "cookies.sqlite"},
		},
		{
			name:   "linux path",
			in:     "read /home/jane/.mozilla/firefox/abcd.default/storage/default: is a directory",
			want:   "read <path>: is a directory",
			secret: []string{"jane", "abcd.default"},
		},
		{
			name:   "windows path",
			in:     `open C:\Users\Jane\AppData\Local\notte\config.json: access denied`,
			want:   "open <path>: access denied",
			secret: []string{"Jane"},
		},
		{
			name:   "relative path",
			in:     "no cookie database in Profiles/k3x9.default/cookies.sqlite",
			want:   "no cookie database in <path>",
			secret: []string{"k3x9"},
		},
		{
			name:   "url with query",
			in:     "Get https://mail.example.com/inbox?token=abc123def456: dial tcp: lookup failed",
			want:   "Get <url>: dial tcp: lookup failed",
			secret: []string{"mail.example.com", "abc123def456"},
		},
		{
			name:   "email",
			in:     "no account for jane.doe+notte@example.co.uk",
			want:   "no account for <email>",
			secret: []string{"jane.doe"},
		},
		{
			name:   "flag value echoed in quotes",
			in:     `invalid --mode "merge-everything": expected "replace" or "append"`,
			want:   "invalid --mode <s>: expected <s> or <s>",
			secret: []string{"merge-everything"},
		},
		{
			name:   "cobra invalid argument",
			in:     `invalid argument "ten" for "--timeout" flag: strconv.ParseInt: parsing "ten": invalid syntax`,
			want:   "invalid argument <s> for <s> flag: <name>: parsing <s>: invalid syntax",
			secret: []string{"ten"},
		},
		{
			name:   "single-quoted profile name",
			in:     "no local profile matches 'Work Account'",
			want:   "no local profile matches <s>",
			secret: []string{"Work Account"},
		},
		{
			name:   "notte api key",
			in:     "authentication error: invalid - key sk-notte-4f2a9c1b8d7e6f5a4b3c2d1e0f rejected",
			want:   "authentication error: invalid - key <key> rejected",
			secret: []string{"4f2a9c1b8d7e6f5a4b3c2d1e0f"},
		},
		{
			name:   "bearer token",
			in:     "header Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
			secret: []string{"eyJhbGciOiJIUzI1NiJ9", "dozjgNryP4J3jVmNHl0w5N"},
		},
		{
			name:   "cookie value",
			in:     "cookie SID=g.a000kAhDv4Q3E7kH2pXYZ0bT1nqfR9sLmW8u is not valid",
			secret: []string{"g.a000kAhDv4Q3E7kH2pXYZ0bT1nqfR9sLmW8u", "kAhDv4Q3E7kH2pXYZ0bT1nqfR9sLmW8u"},
		},
		{
			name:   "tailnet machine name",
			in:     "andreas-macbook.tail1234.ts.net is not approved as an exit node: approve it in the admin console",
			want:   "<name> is not approved as an exit node: approve it in the admin console",
			secret: []string{"andreas", "tail1234"},
		},
		{
			name:   "ip addresses",
			in:     "tunnel <s> is not routing: the session left from 203.0.113.7, but this machine is at 198.51.100.23.",
			want:   "tunnel <s> is not routing: the session left from <ip>, but this machine is at <ip>.",
			secret: []string{"203.0.113", "198.51.100"},
		},
		{
			name:   "dial error after a scrubbed url",
			in:     "could not reach https://api.mycorp.internal: dial tcp: lookup api.mycorp.internal: no such host",
			want:   "could not reach <url>: dial tcp: lookup <name>: no such host",
			secret: []string{"mycorp"},
		},
		{
			name:   "dial error with ip and port",
			in:     "dial tcp 10.1.2.3:9222: connect: connection refused",
			want:   "dial tcp <ip>: connect: connection refused",
			secret: []string{"10.1.2.3", "9222"},
		},
		{
			name:   "ipv6",
			in:     "dial tcp [2001:db8::1]:9222: connect: connection refused",
			secret: []string{"2001", "db8"},
		},
		{
			name:   "downloaded file name",
			in:     "failed to download statement-John-Doe-March.pdf: unexpected EOF",
			want:   "failed to download <name>: unexpected EOF",
			secret: []string{"John"},
		},
		{
			name:   "key file name",
			in:     "the credential comes from NOTTE_API_KEY_FILE (secrets.txt)",
			want:   "the credential comes from NOTTE_API_KEY_FILE (<name>)",
			secret: []string{"secrets.txt"},
		},
		{
			name:   "apostrophe inside a quoted name",
			in:     "no local profile matches 'Andrea's work'",
			want:   "no local profile matches <s>",
			secret: []string{"Andrea", "work"},
		},
		{
			name:   "named secrets",
			in:     "bad config api_key: Hunter2Password, password=abc; Authorization: Bearer shorttok",
			secret: []string{"Hunter2Password", "abc;", "shorttok"},
		},
		{
			name:   "relative path with one separator",
			in:     "failed to access file: stat clients/payroll.csv: no such file or directory",
			want:   "failed to access file: stat <path>: no such file or directory",
			secret: []string{"clients", "payroll"},
		},
		{
			name: "versions stay",
			in:   "notte-cli 0.0.92 needs at least 0.0.90",
			want: "notte-cli 0.0.92 needs at least 0.0.90",
		},
		{
			name: "session id",
			in:   "API error (404): NOT_FOUND - session 8c1f3e2a-9b7d-4c6e-a5f4-3d2c1b0a9e8f not found",
			want: "API error (404): NOT_FOUND - session <id> not found",
		},
		{
			name: "the firefox sql error stays readable",
			in:   "could not read cookies: SQL logic error: no such table: moz_cookies (1)",
			want: "could not read cookies: SQL logic error: no such table: moz_cookies (1)",
		},
		{
			name: "status ranges are not paths",
			in:   "cookie import failed (HTTP 4xx/5xx); browser values were not printed",
			want: "cookie import failed (HTTP 4xx/5xx); browser values were not printed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Scrub(tc.in)
			if tc.want != "" && got != tc.want {
				t.Fatalf("Scrub(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
			for _, s := range tc.secret {
				if strings.Contains(got, s) {
					t.Fatalf("Scrub(%q) = %q still contains %q", tc.in, got, s)
				}
			}
		})
	}
}

func TestNormalizeGroupsByShape(t *testing.T) {
	a := normalize(`browser state is 9437184 bytes, over the 8 MiB limit for "Work"`)
	b := normalize(`browser state is 12582912 bytes, over the 8 MiB limit for "Personal"`)
	if a != b {
		t.Fatalf("same failure normalized differently:\n%q\n%q", a, b)
	}
	if want := "browser state is <n> bytes, over the <n> MiB limit for <s>"; a != want {
		t.Fatalf("got %q, want %q", a, want)
	}
}
