package errors

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestRedactURLDropsQueryFragmentAndUserinfo(t *testing.T) {
	cases := map[string]string{
		"https://b.s3.amazonaws.com/f/code.py?X-Amz-Signature=SECRET&X-Amz-Credential=AK": "https://b.s3.amazonaws.com/f/code.py",
		"https://user:SECRET@files.test:8443/a#SECRET":                                    "https://files.test:8443/a", // pragma: allowlist secret
		"https://files.test?SECRET":                                                       "https://files.test",
		"https://files.test#SECRET":                                                       "https://files.test",
		"https://files.test/a#frag?SECRET":                                                "https://files.test/a",
		"HTTPS://Files.Test/A?SECRET":                                                     "HTTPS://Files.Test/A",
		`https:\\user:SECRET@files.test\a?SECRET`:                                         `https:\\files.test\a`, // pragma: allowlist secret
		"\t https://files.test/a\n?SECRET \x00":                                           "https://files.test/a",
		"https://files.test/a%3Fb?SECRET":                                                 "https://files.test/a%3Fb",
		"https://[::1]:9000/a?SECRET":                                                     "https://[::1]:9000/a",
		"//user:SECRET@files.test/a?SECRET":                                               "//files.test/a",         // pragma: allowlist secret
		"user:SECRET@files.test/a?SECRET":                                                 "files.test/a",           // pragma: allowlist secret
		`https://user:pa\ss@files.test/a?SECRET`:                                          "https://files.test/a",   // pragma: allowlist secret
		`https://user:SECRET\x@files.test\a/b`:                                            `https://files.test\a/b`, // pragma: allowlist secret
		`https://evil.test\@files.test/a`:                                                 "https://files.test/a",
		"https://files.test/a@b/c?SECRET":                                                 "https://files.test/a@b/c",
		"https://files.test/a":                                                            "https://files.test/a",
	}
	for raw, want := range cases {
		got := RedactURL(raw)
		if got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", raw, got, want)
		}
		if strings.Contains(got, "SECRET") {
			t.Errorf("RedactURL(%q) kept the secret: %q", raw, got)
		}
	}
}

func TestRedactURLErrorNamesTheRequestWithoutItsSignature(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	signed := "http://" + addr + "/code.py?X-Amz-Signature=SECRET-SIG"
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, signed, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = http.DefaultClient.Do(req)
	if err == nil {
		t.Fatal("expected the request to a closed port to fail")
	}
	if !strings.Contains(err.Error(), "SECRET-SIG") {
		t.Fatalf("net/http no longer writes the URL into its error, update this test: %v", err)
	}
	redacted := RedactURLError(err)
	if strings.Contains(redacted.Error(), "SECRET-SIG") {
		t.Fatalf("redacted error kept the signature: %v", redacted)
	}
	if want := `Get "http://` + addr + `/code.py": `; !strings.HasPrefix(redacted.Error(), want) {
		t.Fatalf("redacted error = %q, want prefix %q", redacted, want)
	}

	if other := context.Canceled; RedactURLError(other) != other {
		t.Fatal("an error that is not a *url.Error must be returned as is")
	}
}
