package app

// Close ordering: Close cancels the worker, waits for it to
// fully stop, then closes the database handles, so no worker
// pass ever queries a closed handle (an updater-driven restart
// would otherwise fill the log with "sql: database is closed").

import (
	"bytes"
	"context"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"evesynapse/internal/pgtest"
)

// syncLogBuf is a goroutine-safe log sink (the worker may log
// while the test reads).
type syncLogBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestCloseWaitsForWorkerBeforeClosingDB(t *testing.T) {
	logs := &syncLogBuf{}
	log.SetOutput(logs)
	defer log.SetOutput(log.Writer())

	cfg := Config{
		databaseURL: pgtest.FreshDSN(t),
		// Refuse-fast SDE source: the worker's first SDE
		// maintenance tick tries an import against it and
		// fails immediately instead of downloading anything.
		sdeAPIURL: "http://127.0.0.1:1/",
	}
	application, err := New(cfg)
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	closed := make(chan struct{})
	go func() {
		application.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(60 * time.Second):
		t.Fatal("Close did not return: worker never stopped")
	}

	// The worker fully stopped before Close returned.
	select {
	case <-application.workerDone:
	default:
		t.Fatal("workerDone not closed when Close returned")
	}
	// And only then did the handles close.
	if err := application.db.PingContext(context.Background()); err == nil {
		t.Fatal("db still open after Close")
	}
	if err := application.pool.Ping(context.Background()); err == nil {
		t.Fatal("pool still open after Close")
	}
	if strings.Contains(logs.String(), "database is closed") {
		t.Fatalf("shutdown logged a closed-database error:\n%s", logs.String())
	}
}

func TestCloseWaitsForTrackedSnapshotBuildsBeforeClosingDB(t *testing.T) {
	application, err := New(Config{
		databaseURL: pgtest.FreshDSN(t),
		noWorker:    true,
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var snap memSnapshot[int]
	snap.kick(application.workerCtx, application.startBackground, "test snapshot", func(ctx context.Context) error {
		close(started)
		<-release
		// The database handles must still be open until this build returns.
		if err := application.db.PingContext(context.Background()); err != nil {
			t.Errorf("db closed while tracked snapshot build was still running: %v", err)
		}
		return nil
	})
	<-started

	closed := make(chan struct{})
	go func() {
		application.Close()
		close(closed)
	}()

	select {
	case <-closed:
		t.Fatal("Close returned while tracked snapshot build was still running")
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return after tracked snapshot build finished")
	}

	// Post-close kicks must refuse cleanly without panicking or leaving building set.
	ranAfterClose := false
	snap.kick(context.Background(), application.startBackground, "post close", func(ctx context.Context) error {
		ranAfterClose = true
		return nil
	})
	if ranAfterClose {
		t.Fatal("snapshot build ran after Close")
	}
	snap.mu.RLock()
	stillBuilding := snap.building
	snap.mu.RUnlock()
	if stillBuilding {
		t.Fatal("snapshot building flag remained set after refused post-close kick")
	}
}
