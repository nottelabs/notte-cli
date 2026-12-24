package browser

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"regexp"
	"strings"
)

// OPFSFile is one file of an origin private file system (OPFS) in the cloud
// profile's format: its path from the origin's OPFS root, its size and its
// bytes, gzipped, in standard base64.
type OPFSFile struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	GzipBase64 string `json:"gzip_base64"`
}

// MaxOPFSFileBytes is the largest file a cloud profile keeps, uncompressed.
const MaxOPFSFileBytes = 4 * 1024 * 1024

type opfsEntry struct {
	directory string
	name      *regexp.Regexp
}

// authOPFSFiles are the only OPFS files a profile keeps, as the API allows
// them (notte_cdp.profile_state.AUTH_OPFS_FILES): a directory of the origin's
// OPFS and the names in it. X Chat keeps its end-to-end encryption keys in
// backups/chat_<user id>.db; without it a cloud session asks for the Chat PIN.
var authOPFSFiles = map[string][]opfsEntry{
	"https://x.com": {{directory: "backups", name: regexp.MustCompile(`^chat_[0-9]+\.db$`)}},
}

// opfsOrigins are the origins whose OPFS files a sync reads, within domains.
func opfsOrigins(domains []string) []string {
	var out []string
	for origin := range authOPFSFiles {
		if _, ok := storageOrigin(origin, domains); ok {
			out = append(out, origin)
		}
	}
	return out
}

func opfsPathAllowed(origin, path string) bool {
	for _, entry := range authOPFSFiles[origin] {
		prefix := entry.directory + "/"
		if strings.HasPrefix(path, prefix) && entry.name.MatchString(path[len(prefix):]) {
			return true
		}
	}
	return false
}

func encodeOPFSFile(path string, data []byte) (OPFSFile, error) {
	var buf bytes.Buffer
	writer := gzip.NewWriter(&buf)
	if _, err := writer.Write(data); err != nil {
		return OPFSFile{}, err
	}
	if err := writer.Close(); err != nil {
		return OPFSFile{}, err
	}
	return OPFSFile{Path: path, Size: int64(len(data)), GzipBase64: base64.StdEncoding.EncodeToString(buf.Bytes())}, nil
}

// readOPFSScript reads a live page's allowed OPFS files ({directory, name}
// entries, name a full-match regex), gzipped in the page, as
// {origin, files: [{path, size, gzip_base64}], skipped}: a file over maxBytes
// is counted in skipped, not read. It never creates a directory or file. Like
// readWebStorage, it runs only through evaluateInPageWorld.
const readOPFSScript = `(async (entries, maxBytes) => {
  const encode = (bytes) => { let s = ''; for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000)); return btoa(s); };
  const files = [];
  let skipped = 0;
  if (navigator.storage && navigator.storage.getDirectory) {
    const root = await navigator.storage.getDirectory();
    for (const {directory, name} of entries) {
      const pattern = new RegExp(name);
      let dir = root;
      try { for (const part of directory.split('/')) dir = await dir.getDirectoryHandle(part); }
      catch (e) { if (e && e.name === 'NotFoundError') continue; throw e; }
      for await (const [entryName, handle] of dir.entries()) {
        if (handle.kind !== 'file' || !pattern.test(entryName)) continue;
        const file = await handle.getFile();
        if (file.size > maxBytes) { skipped += 1; continue; }
        const gzipped = new Uint8Array(await new Response(file.stream().pipeThrough(new CompressionStream('gzip'))).arrayBuffer());
        files.push({path: directory + '/' + entryName, size: file.size, gzip_base64: encode(gzipped)});
      }
    }
  }
  return JSON.stringify({origin: location.origin, files, skipped});
})`
