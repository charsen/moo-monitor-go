package cloudsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	"gitee.com/charsen/moo-monitor-go/buffer"
	"gitee.com/charsen/moo-monitor-go/records"
)

type Client interface {
	Send(context.Context, []buffer.Snapshot) (Receipt, error)
}

// maxBatchSize bounds one intake batch so a caller cannot force an
// unbounded JSON body or receipt slice. PHP defaults to 100.
const maxBatchSize = 1000

type Config struct{ BatchSize *int }
type Rejected struct{ Hash, Reason string }
type Result struct {
	Scanned, Changed, Sent, Confirmed, Pending int
	// Remaining counts this round's selected versions without a validated, applied disposition.
	// Pending remains the incremental unconfirmed count; historical ACKs may make it zero during a failed replay.
	Remaining int
	Rejected  []Rejected
	Busy      bool
	Cursor    string
}

var ErrPending = errors.New("snapshots remain pending")

type Syncer struct{ *synchronizer[records.Record] }
type snapshotStore[R any] interface {
	Snapshot(context.Context) ([]buffer.VersionedSnapshot[R], error)
	Compare(context.Context, buffer.VersionedSnapshot[R], buffer.Decision) (bool, error)
	ScopeRoot() (string, os.FileInfo, error)
}
type snapshotClient[R any] interface {
	Send(context.Context, []buffer.VersionedSnapshot[R]) (Receipt, error)
}
type synchronizer[R any] struct {
	gate                chan struct{}
	root                *os.Root
	path                string
	store               snapshotStore[R]
	client              snapshotClient[R]
	batchSize           int
	stateName, lockName string
	fault               func(string) error
	writeTest           func(*os.File, []byte) (int, error)
}

func New(store *buffer.Buffer, client Client, config Config) (*Syncer, error) {
	if store == nil || client == nil {
		return nil, errors.New("sync requires explicit buffer and client")
	}
	common, err := newSynchronizer[records.Record](store, client, config, stateFile, lockFile)
	if err != nil {
		return nil, err
	}
	return &Syncer{common}, nil
}
func newSynchronizer[R any](store snapshotStore[R], client snapshotClient[R], config Config, stateName, lockName string) (*synchronizer[R], error) {
	if store == nil || client == nil {
		return nil, errors.New("sync requires explicit buffer and client")
	}
	if config.BatchSize != nil && (*config.BatchSize < 1 || *config.BatchSize > maxBatchSize) {
		return nil, ErrPushConfig
	}
	syncer, err := newStateAccess[R](store, stateName, lockName)
	if err != nil {
		return nil, err
	}
	syncer.client = client
	if config.BatchSize != nil {
		syncer.batchSize = *config.BatchSize
	}
	return syncer, nil
}

// newStateAccess is the shared scope/lock owner for Sync and client-free status readers.
func newStateAccess[R any](store snapshotStore[R], stateName, lockName string) (*synchronizer[R], error) {
	root, path, err := openStateRoot(store)
	if err != nil {
		return nil, err
	}
	syncer := &synchronizer[R]{stateName: stateName, lockName: lockName, gate: make(chan struct{}, 1), root: root, path: path, store: store, batchSize: 100}
	syncer.gate <- struct{}{}
	if err = syncer.prepareLock(); err != nil {
		root.Close()
		return nil, err
	}
	return syncer, nil
}
func (s *synchronizer[R]) Close() error {
	<-s.gate
	defer func() { s.gate <- struct{}{} }()
	if s.root == nil {
		return nil
	}
	err := s.root.Close()
	s.root = nil
	return err
}

// Sync never holds the buffer's hot lock during Send. A separate nonblocking lock owns the ledger.
func (s *synchronizer[R]) Sync(ctx context.Context) (Result, error) {
	return s.SyncWithOptions(ctx, SyncOptions{Mode: Incremental})
}
func (s *synchronizer[R]) SyncWithOptions(ctx context.Context, options SyncOptions) (Result, error) {
	result := Result{Rejected: []Rejected{}}
	if ctx == nil || !validSelectionMode(options.Mode) {
		return result, ErrPushConfig
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	// The invocation gate and scope lock protect the same durable ACK ledger.
	select {
	case <-s.gate:
		defer func() { s.gate <- struct{}{} }()
	default:
		result.Busy = true
		return result, nil
	}
	if s.root == nil {
		return result, errors.New("syncer is closed")
	}
	lock, ok, err := s.lock()
	if err != nil {
		return result, err
	}
	if !ok {
		result.Busy = true
		return result, nil
	}
	defer lock.Close()
	ledger, err := s.load()
	if err != nil {
		return result, err
	}
	suppressed, err := s.loadSuppression()
	if err != nil {
		return result, err
	}
	// Work from one snapshot set; confirmations apply only to exact versions.
	snapshots, err := s.store.Snapshot(ctx)
	if err != nil {
		return result, err
	}
	result.Scanned = len(snapshots)
	live := map[string]buffer.VersionedSnapshot[R]{}
	for _, snapshot := range snapshots {
		live[snapshot.Hash] = snapshot
	}
	for hash, value := range ledger.Confirmed {
		current, exists := live[hash]
		if !exists || !matches(value, current) {
			delete(ledger.Confirmed, hash)
		}
	}
	selected := []buffer.VersionedSnapshot[R]{}
	for _, snapshot := range snapshots {
		if selectionReason(snapshot, ledger.Confirmed[snapshot.Hash], suppressed.Entries[snapshot.Hash], options.Mode) == selectionSelected {
			selected = append(selected, snapshot)
		}
	}
	result.Changed = len(selected)
	result.Remaining = len(selected)
	result.Pending = countPendingSnapshots(snapshots, ledger, suppressed)
	ledger.Cursor = safeCursor(ledger.Cursor, snapshots, ledger.Confirmed)
	// Persist pruning / a regressed safe prefix before transport; it confirms no new snapshot.
	if err = s.save(ledger); err != nil {
		return result, err
	}
	result.Cursor = ledger.Cursor
	var pendingCause error
	// Finish validation, local CAS and ACK persistence before the next batch.
	for start := 0; start < len(selected); start += s.batchSize {
		batch := selected[start:min(start+s.batchSize, len(selected))]
		receipt, err := s.client.Send(ctx, batch)
		result.Sent += len(batch)
		if err != nil {
			return result, fmt.Errorf("send snapshots: %w", err)
		}
		if err = validate(receipt, batch); err != nil {
			return result, err
		}
		pendingCause = errors.Join(pendingCause, s.applyValidatedReceipt(ctx, batch, receipt, &ledger, &result))
		ledger.Cursor = safeCursor(ledger.Cursor, snapshots, ledger.Confirmed)
		result.Pending = countPendingSnapshots(snapshots, ledger, suppressed)
		if err = s.save(ledger); err != nil {
			return result, fmt.Errorf("persist acknowledgements: %w", err)
		}
		result.Cursor = ledger.Cursor
	}
	if result.Pending > 0 || result.Remaining > 0 {
		return result, errors.Join(ErrPending, pendingCause)
	}
	return result, nil
}

// A replay can select a previously acknowledged version. Pending always
// counts incremental work, independently of what the current round selected.
func countPendingSnapshots[R any](snapshots []buffer.VersionedSnapshot[R], ledger state, suppressed suppressionLedger) int {
	count := 0
	for _, snapshot := range snapshots {
		if pendingSnapshot(snapshot, ledger.Confirmed[snapshot.Hash], suppressed.Entries[snapshot.Hash]) {
			count++
		}
	}
	return count
}

func matches[R any](value Confirmed, snapshot buffer.VersionedSnapshot[R]) bool {
	return value.Digest == snapshot.Digest && value.Timestamp == snapshot.Timestamp && value.Bucket == snapshot.Bucket
}

// A timestamp group with any hole blocks that group; fingerprints, never time alone, select sends.
func safeCursor[R any](previous string, snapshots []buffer.VersionedSnapshot[R], confirmed map[string]Confirmed) string {
	type cursorSnapshot struct {
		index int
		at    time.Time
	}
	ordered := make([]cursorSnapshot, len(snapshots))
	for i, snapshot := range snapshots {
		at, _ := time.Parse(time.RFC3339Nano, snapshot.Timestamp)
		ordered[i] = cursorSnapshot{index: i, at: at}
	}
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].at.Before(ordered[j].at)
	})
	candidate := previous
	candidateAt, _ := time.Parse(time.RFC3339Nano, candidate)
	for start := 0; start < len(ordered); {
		timestamp := ordered[start].at
		end := start
		complete := true
		for end < len(ordered) {
			next := ordered[end].at
			if !timestamp.Equal(next) {
				break
			}
			snapshot := snapshots[ordered[end].index]
			if !matches(confirmed[snapshot.Hash], snapshot) {
				complete = false
			}
			end++
		}
		if !complete {
			if candidate != "" && !candidateAt.Before(timestamp) {
				candidate = ""
				candidateAt = time.Time{}
				for _, earlier := range ordered[:start] {
					snapshot := snapshots[earlier.index]
					if matches(confirmed[snapshot.Hash], snapshot) {
						candidate = snapshot.Timestamp
						candidateAt = earlier.at
					}
				}
			}
			return candidate
		}
		if candidate == "" || timestamp.After(candidateAt) {
			candidate = snapshots[ordered[start].index].Timestamp
			candidateAt = timestamp
		}
		start = end
	}
	return candidate
}
