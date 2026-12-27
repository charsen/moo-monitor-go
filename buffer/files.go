package buffer

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

const (
	// maxRecordFileBytes bounds one record/receipt file held in memory. Valid
	// records stay far below this; a larger file is corruption and must not be
	// read into the process.
	maxRecordFileBytes = 32 << 20
	// maxBucketEntries bounds one directory enumeration so Count/List cannot
	// allocate an unbounded slice for a damaged or hostile bucket.
	maxBucketEntries = 10000
)

func ensureDirectory(root *os.Root, name string) error {
	err := root.Mkdir(name, 0700)
	created := err == nil
	if err != nil && !errors.Is(err, os.ErrExist) {
		return errors.New("cannot create private buffer directory")
	}
	info, err := root.Lstat(name)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return errors.New("unsafe buffer directory")
	}
	if created {
		parent, err := root.Open(".")
		if err != nil {
			return fmt.Errorf("cannot open buffer parent for sync: %w", err)
		}
		syncErr := parent.Sync()
		closeErr := parent.Close()
		if syncErr != nil {
			return fmt.Errorf("cannot sync new buffer directory entry: %w", syncErr)
		}
		if closeErr != nil {
			return fmt.Errorf("cannot close buffer parent: %w", closeErr)
		}
	}
	return nil
}

func (b *store[R, S, V]) prepareFiles() error {
	for _, dir := range append(append([]string{}, buckets...), "overflow") {
		if err := ensureDirectory(b.root, dir); err != nil {
			return err
		}
	}
	if err := b.safe(".buffer.lock", true); err != nil {
		return err
	}
	file, err := b.root.OpenFile(".buffer.lock", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if errors.Is(err, os.ErrExist) {
		return b.safe(".buffer.lock", false)
	}
	if err != nil {
		return errors.New("cannot create buffer lock")
	}
	if err = file.Sync(); err != nil {
		file.Close()
		return errors.New("cannot sync buffer lock")
	}
	if err = file.Close(); err != nil {
		return errors.New("cannot close buffer lock")
	}
	return b.syncDirectory(".")
}

// inspect validates every component of one cleaned relative path and
// returns the final entry, avoiding a second Lstat when callers need it.
func (b *store[R, S, V]) inspect(name string, missing bool) (os.FileInfo, error) {
	if name == "" || path.IsAbs(name) || path.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") {
		return nil, errors.New("invalid buffer relative path")
	}
	for start := 0; ; {
		end := len(name)
		last := true
		if slash := strings.IndexByte(name[start:], '/'); slash >= 0 {
			end = start + slash
			last = false
		}
		current := name[:end]
		info, err := b.root.Lstat(current)
		if errors.Is(err, os.ErrNotExist) && missing && last {
			return nil, nil
		}
		if err != nil {
			return nil, errors.New("cannot inspect buffer path")
		}
		if info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("unsafe buffer link or permissions")
		}
		if !last {
			if !info.IsDir() {
				return nil, errors.New("buffer parent is not a directory")
			}
			start = end + 1
			continue
		}
		if !info.Mode().IsRegular() && !info.IsDir() {
			return nil, errors.New("buffer entry is not a regular file or directory")
		}
		return info, nil
	}
}

func (b *store[R, S, V]) safe(name string, missing bool) error {
	_, err := b.inspect(name, missing)
	return err
}

func (b *store[R, S, V]) read(name string) ([]byte, bool, error) {
	info, err := b.inspect(name, true)
	if err != nil {
		return nil, false, err
	}
	if info == nil {
		return nil, false, nil
	}
	if !info.Mode().IsRegular() {
		return nil, false, errors.New("cannot read buffer regular file")
	}
	if info.Size() > maxRecordFileBytes {
		return nil, false, errors.New("buffer file exceeds size limit")
	}
	data, err := b.root.ReadFile(name)
	if err != nil {
		return nil, false, errors.New("cannot read buffer file")
	}
	return data, true, nil
}

func (b *store[R, S, V]) atomicWrite(name string, data []byte) error {
	if err := b.safe(name, true); err != nil {
		return err
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return errors.New("cannot create buffer temporary name")
	}
	temp := name + ".tmp-" + hex.EncodeToString(suffix[:])
	file, err := b.root.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("cannot create buffer temporary file")
	}
	defer func() { file.Close(); b.root.Remove(temp) }()
	var n int
	if b.writeTest != nil {
		n, err = b.writeTest(file, data)
	} else {
		n, err = file.Write(data)
	}
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return fmt.Errorf("cannot completely write buffer file: %w", err)
	}
	if err = file.Sync(); err != nil {
		return fmt.Errorf("cannot sync buffer file: %w", err)
	}
	if err = file.Close(); err != nil {
		return fmt.Errorf("cannot close buffer file: %w", err)
	}
	if err = b.check("rename:" + name); err != nil {
		return fmt.Errorf("cannot replace buffer file: %w", err)
	}
	if err = b.root.Rename(temp, name); err != nil {
		return fmt.Errorf("cannot replace buffer file: %w", err)
	}
	return b.syncDirectory(path.Dir(name))
}

func (b *store[R, S, V]) syncDirectory(name string) error {
	if err := b.check("sync:" + name); err != nil {
		return fmt.Errorf("cannot sync buffer directory: %w", err)
	}
	dir, err := b.root.Open(name)
	if err != nil {
		return errors.New("cannot open buffer directory for sync")
	}
	defer dir.Close()
	if err = dir.Sync(); err != nil {
		return fmt.Errorf("cannot sync buffer directory: %w", err)
	}
	return nil
}

func (b *store[R, S, V]) remove(name string) error {
	if err := b.safe(name, true); err != nil {
		return err
	}
	if err := b.check("remove:" + name); err != nil {
		return fmt.Errorf("cannot remove buffer file: %w", err)
	}
	err := b.root.Remove(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot remove buffer file: %w", err)
	}
	return b.syncDirectory(path.Dir(name))
}

func (b *store[R, S, V]) entries(bucket string) ([]string, error) {
	if err := b.safe(bucket, false); err != nil {
		return nil, err
	}
	dir, err := b.root.Open(bucket)
	if err != nil {
		return nil, errors.New("cannot open buffer bucket")
	}
	defer dir.Close()
	files, err := readDirLimited(dir, maxBucketEntries)
	if err != nil {
		return nil, fmt.Errorf("cannot list buffer bucket: %w", err)
	}
	names := []string{}
	for _, file := range files {
		name := file.Name()
		if file.Type()&os.ModeSymlink != 0 || file.IsDir() {
			return nil, errors.New("buffer record entry is not a regular file")
		}
		if strings.Contains(name, ".tmp-") {
			continue
		} // Owned interrupted atomic-write remnants are never records.
		if !strings.HasSuffix(name, ".yaml") {
			return nil, errors.New("unknown entry in buffer bucket")
		}
		hash := strings.TrimSuffix(name, ".yaml")
		if !validHash.MatchString(hash) {
			return nil, errors.New("invalid buffer record filename")
		}
		if err = b.safe(bucket+"/"+name, false); err != nil {
			return nil, err
		}
		names = append(names, hash)
	}
	sort.Strings(names)
	return names, nil
}

// readDirLimited reads at most limit entries plus one sentinel, so callers can
// reject an oversized directory without materializing every entry first.
func readDirLimited(dir *os.File, limit int) ([]os.DirEntry, error) {
	entries, err := dir.ReadDir(limit + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > limit {
		return nil, errors.New("buffer bucket has too many entries")
	}
	return entries, nil
}

func (b *store[R, S, V]) count(status string) (int, error) {
	total := 0
	for _, bucket := range buckets {
		if status != "all" && status != bucket {
			continue
		}
		hashes, err := b.entries(bucket)
		if err != nil {
			return 0, err
		}
		total += len(hashes)
	}
	return total, nil
}

func (b *store[R, S, V]) list(status string, limit int) ([]V, error) {
	type datedRow struct {
		value    V
		lastSeen time.Time
	}
	rows := []datedRow{}
	for _, bucket := range buckets {
		if status != "all" && status != bucket {
			continue
		}
		hashes, err := b.entries(bucket)
		if err != nil {
			return nil, err
		}
		for _, hash := range hashes {
			record, err := b.readRecord(bucket, hash)
			if err != nil {
				return nil, err
			}
			if record == nil {
				return nil, errors.New("buffer record disappeared while locked")
			}
			state := b.builder.State(*record)
			// Compare parsed instants, not ISO strings: records may carry
			// different UTC offsets and still represent the same timeline.
			lastSeen, err := time.Parse(time.RFC3339Nano, state.LastSeen)
			if err != nil {
				// One damaged row must not hide every healthy record in the scope.
				b.skippedList.Add(1)
				slog.Warn("buffer record skipped from list", "bucket", bucket, "hash", hash, "error", err)
				continue
			}
			rows = append(rows, datedRow{value: b.builder.Row(bucket, *record), lastSeen: lastSeen})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].lastSeen.After(rows[j].lastSeen) })
	if limit < 0 {
		limit = max(0, len(rows)+limit)
	}
	if limit < len(rows) {
		rows = rows[:limit]
	}
	result := make([]V, 0, len(rows))
	for _, row := range rows {
		result = append(result, row.value)
	}
	return result, nil
}

// SkippedRecords reports how many records List skipped because LastSeen was
// invalid. The counter is cumulative: a bad row still on disk is counted again
// on every listing, so callers should compare successive samples.
func (b *store[R, S, V]) SkippedRecords() uint64 { return b.skippedList.Load() }
