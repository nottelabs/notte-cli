//go:build !js

package browser

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/journal"
	"github.com/syndtr/goleveldb/leveldb/opt"
)

// // Chromium stores keys as _<serialized StorageKey>\x00<encoded key>. A plain
// first-party StorageKey is its HTTP(S) origin. Partitioned StorageKeys carry
// additional separators and are excluded rather than flattened into logins.
func (p Profile) readChromiumStorage(domains []string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	source := filepath.Join(p.path, "Local Storage", "leveldb")
	if _, err := os.Stat(source); os.IsNotExist(err) {
		return out, nil
	} else if err != nil {
		return nil, fmt.Errorf("could not inspect local storage")
	}
	db, cleanup, err := openLevelDBSnapshot(source, "local storage", 512*1024*1024)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	iter := db.NewIterator(nil, nil)
	defer iter.Release()
	bytesRead := 0
	// over is nil until the read passes MaxStateBytes; then it holds the
	// sizes of the origins read after that, which are measured, not kept.
	var over map[string]int
	for iter.Next() {
		key := iter.Key()
		if len(key) == 0 || key[0] != '_' {
			continue
		}
		originBytes, itemKey, ok := bytes.Cut(key[1:], []byte{0})
		if !ok {
			continue
		}
		origin, allowed := storageOrigin(string(originBytes), domains)
		if !allowed {
			continue
		}
		if len(itemKey) > 2*MaxStateBytes+1 || len(iter.Value()) > 2*MaxStateBytes+1 {
			return nil, fmt.Errorf("selected local storage exceeds the 8 MiB sync limit")
		}
		name, err := decodeChromeString(itemKey)
		if err != nil {
			return nil, err
		}
		value, err := decodeChromeString(iter.Value())
		if err != nil {
			return nil, err
		}
		bytesRead += len(name) + len(value)
		if over == nil && bytesRead > MaxStateBytes {
			over = map[string]int{}
		}
		if over != nil {
			over[origin] += len(name) + len(value)
			continue
		}
		if out[origin] == nil {
			out[origin] = map[string]string{}
		}
		out[origin][name] = value
	}
	if err := iter.Error(); err != nil {
		return nil, fmt.Errorf("local storage snapshot is corrupt; nothing was uploaded")
	}
	if over != nil {
		return nil, newStateTooLarge(State{LocalStorage: out}, over)
	}
	return out, nil
}

// openLevelDBSnapshot opens a read-only private copy of the LevelDB database in
// source (no larger than maxBytes). A multi-file copy is valid only while the
// source stays unchanged: a WAL append, compaction or manifest rotation during
// the copy fails rather than open a mix of database versions. label names the
// database in errors.
func openLevelDBSnapshot(source, label string, maxBytes int64) (*leveldb.DB, func(), error) {
	changed := fmt.Errorf("%s changed while being copied; close the browser and retry", label)
	tmp, err := os.MkdirTemp("", "notte-storage-")
	if err != nil {
		return nil, nil, err
	}
	removeTmp := func() { _ = os.RemoveAll(tmp) }
	entries, err := os.ReadDir(source)
	if err != nil {
		removeTmp()
		return nil, nil, fmt.Errorf("could not read %s directory", label)
	}
	var copied int64
	type fileVersion struct {
		size     int64
		modified int64
	}
	versions := map[string]fileVersion{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !levelDBFile(name) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			removeTmp()
			return nil, nil, changed
		}
		if !info.Mode().IsRegular() {
			removeTmp()
			return nil, nil, fmt.Errorf("%s contains an unexpected file", label)
		}
		copied += info.Size()
		versions[name] = fileVersion{info.Size(), info.ModTime().UnixNano()}
		if copied > maxBytes {
			removeTmp()
			return nil, nil, fmt.Errorf("%s database is too large; use --cdp-url with --domain", label)
		}
		if err := copyFile(filepath.Join(source, name), filepath.Join(tmp, name)); err != nil {
			removeTmp()
			return nil, nil, changed
		}
	}
	after, err := os.ReadDir(source)
	if err != nil {
		removeTmp()
		return nil, nil, changed
	}
	for _, entry := range after {
		name := entry.Name()
		if entry.IsDir() || !levelDBFile(name) {
			continue
		}
		info, err := entry.Info()
		version, existed := versions[name]
		if err != nil || !existed || !info.Mode().IsRegular() || version != (fileVersion{info.Size(), info.ModTime().UnixNano()}) {
			removeTmp()
			return nil, nil, changed
		}
		delete(versions, name)
	}
	if len(versions) != 0 {
		removeTmp()
		return nil, nil, changed
	}
	if err := renumberJournals(tmp); err != nil {
		removeTmp()
		return nil, nil, fmt.Errorf("could not read %s log: %w", label, err)
	}
	db, err := leveldb.OpenFile(tmp, &opt.Options{ReadOnly: true, ErrorIfMissing: true, Strict: opt.StrictAll})
	if err != nil {
		removeTmp()
		return nil, nil, fmt.Errorf("could not open %s snapshot: %w", label, err)
	}
	return db, func() { _ = db.Close(); removeTmp() }, nil
}

// journalSeqBase is above any sequence number a browser database reaches and
// leaves room below goleveldb's 56-bit maximum.
const journalSeqBase = uint64(1) << 55

// renumberJournals rewrites the batch sequence numbers in the copied log files
// so that they follow every sequence number the manifest records.
//
// Chromium opens LevelDB with reuse_logs: after a restart it keeps appending to
// the previous log and records the log's highest sequence number in the
// manifest. goleveldb treats a log batch numbered below the manifest's last
// sequence as corrupt: strict mode refuses the database, and the default mode
// skips the batch, dropping writes that exist only in the log. Log batches are
// always newer than the tables, so numbering them above every table entry, in
// file and record order, keeps their meaning. Only the logs the manifest
// selects for recovery are rewritten; goleveldb ignores the others, so an
// obsolete or damaged leftover log must not block the read.
func renumberJournals(dir string) error {
	logNum, prevLogNum, err := manifestLogNumbers(dir)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	type logFile struct {
		num  uint64
		name string
	}
	var logs []logFile
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".log") {
			continue
		}
		num, err := strconv.ParseUint(strings.TrimSuffix(name, ".log"), 10, 64)
		if err != nil || (num < logNum && num != prevLogNum) {
			continue
		}
		logs = append(logs, logFile{num, name})
	}
	sort.Slice(logs, func(i, j int) bool { return logs[i].num < logs[j].num })
	seq := journalSeqBase
	for _, log := range logs {
		path := filepath.Join(dir, log.name)
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		var out bytes.Buffer
		reader := journal.NewReader(in, nil, true, true)
		writer := journal.NewWriter(&out)
		for {
			record, err := reader.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				_ = in.Close()
				return fmt.Errorf("%s: %w", log.name, err)
			}
			batch, err := io.ReadAll(record)
			if err != nil {
				_ = in.Close()
				return fmt.Errorf("%s: %w", log.name, err)
			}
			if len(batch) < 12 {
				_ = in.Close()
				return fmt.Errorf("%s: batch header is truncated", log.name)
			}
			binary.LittleEndian.PutUint64(batch, seq)
			seq += uint64(binary.LittleEndian.Uint32(batch[8:12]))
			w, err := writer.Next()
			if err == nil {
				_, err = w.Write(batch)
			}
			if err != nil {
				_ = in.Close()
				return err
			}
		}
		_ = in.Close()
		if err := writer.Close(); err != nil {
			return err
		}
		if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// manifestLogNumbers returns the log number and previous log number recorded
// in the current manifest: goleveldb replays the logs numbered at least the
// first, plus the one equal to the second.
func manifestLogNumbers(dir string) (logNum, prevLogNum uint64, err error) {
	current, err := os.ReadFile(filepath.Join(dir, "CURRENT"))
	if err != nil {
		return 0, 0, err
	}
	name := strings.TrimSpace(string(current))
	if !strings.HasPrefix(name, "MANIFEST-") || strings.ContainsAny(name, `/\`) {
		return 0, 0, fmt.Errorf("CURRENT names an unexpected manifest")
	}
	file, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = file.Close() }()
	reader := journal.NewReader(file, nil, true, true)
	for {
		record, err := reader.Next()
		if err == io.EOF {
			return logNum, prevLogNum, nil
		}
		if err != nil {
			return 0, 0, fmt.Errorf("%s: %w", name, err)
		}
		edit, err := io.ReadAll(record)
		if err != nil {
			return 0, 0, fmt.Errorf("%s: %w", name, err)
		}
		if err := readVersionEdit(edit, &logNum, &prevLogNum); err != nil {
			return 0, 0, fmt.Errorf("%s: %w", name, err)
		}
	}
}

// readVersionEdit applies the log numbers of one LevelDB version edit
// (db/version_edit.cc) and skips its other fields.
func readVersionEdit(edit []byte, logNum, prevLogNum *uint64) error {
	corrupt := fmt.Errorf("manifest record is corrupt")
	uvarint := func() (uint64, bool) {
		v, n := binary.Uvarint(edit)
		if n <= 0 {
			return 0, false
		}
		edit = edit[n:]
		return v, true
	}
	skipBytes := func() bool {
		n, ok := uvarint()
		if !ok || n > uint64(len(edit)) {
			return false
		}
		edit = edit[n:]
		return true
	}
	// Varints after the tag, then length-prefixed strings, per field.
	fields := map[uint64][2]int{
		1: {0, 1}, // comparator
		3: {1, 0}, // next file number
		4: {1, 0}, // last sequence
		5: {1, 1}, // compact pointer: level, key
		6: {2, 0}, // deleted file: level, number
		7: {3, 2}, // new file: level, number, size, smallest, largest
	}
	for len(edit) > 0 {
		tag, ok := uvarint()
		if !ok {
			return corrupt
		}
		switch tag {
		case 2, 9:
			v, ok := uvarint()
			if !ok {
				return corrupt
			}
			if tag == 2 {
				*logNum = v
			} else {
				*prevLogNum = v
			}
			continue
		}
		shape, known := fields[tag]
		if !known {
			return fmt.Errorf("manifest has an unknown field %d", tag)
		}
		for range shape[0] {
			if _, ok := uvarint(); !ok {
				return corrupt
			}
		}
		for range shape[1] {
			if !skipBytes() {
				return corrupt
			}
		}
	}
	return nil
}

// levelDBFile reports whether name is one of a LevelDB database's own files (LOCK aside).
func levelDBFile(name string) bool {
	return name == "CURRENT" || strings.HasPrefix(name, "MANIFEST-") || strings.HasSuffix(name, ".log") ||
		strings.HasSuffix(name, ".ldb") || strings.HasSuffix(name, ".sst")
}
