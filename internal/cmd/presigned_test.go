package cmd

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func closedPortURL(t *testing.T, path string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	return "http://" + addr + path
}

const signature = "X-Amz-Signature=SECRET-SIG"

func TestDownloadErrorsNameTheObjectWithoutItsSignature(t *testing.T) {
	signed := closedPortURL(t, "/functions/f-1/code.py") + "?X-Amz-Credential=AKIA&" + signature

	err := downloadFileWithContext(context.Background(), signed, filepath.Join(t.TempDir(), "code.py"))
	if err == nil || strings.Contains(err.Error(), "SECRET-SIG") || strings.Contains(err.Error(), "X-Amz-") {
		t.Fatalf("function and file download error = %v", err)
	}
	err = downloadNetworkBatch(signed, t.TempDir(), "batch.json", false)
	if err == nil || strings.Contains(err.Error(), "SECRET-SIG") {
		t.Fatalf("network log download error = %v", err)
	}
	if !strings.Contains(err.Error(), "/functions/f-1/code.py") {
		t.Fatalf("the error should still name the object: %v", err)
	}
}

func TestMalformedPresignedURLErrorHasNoSignature(t *testing.T) {
	_, err := getPresigned(context.Background(), nil, "https://files.test:bad-port/a?"+signature)
	if err == nil || strings.Contains(err.Error(), "SECRET-SIG") {
		t.Fatalf("error = %v", err)
	}
}

// Every request to a presigned URL goes through getPresigned, so its error never
// carries the signature. A new download that sends its own request fails here.
func TestPresignedDownloadsGoThroughGetPresigned(t *testing.T) {
	direct := regexp.MustCompile(`http\.DefaultClient\.Do\(|httpClient\.Get\(|http\.Get\(`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") || file == "presigned.go" {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if loc := direct.FindIndex(source); loc != nil {
			t.Errorf("%s sends a request with %q: send presigned downloads through getPresigned", file, source[loc[0]:loc[1]])
		}
	}
}
