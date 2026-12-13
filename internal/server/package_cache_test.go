package server

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

// mkReadOnlyCache imite un cache de modules Go : répertoires en 0555.
func mkReadOnlyCache(t *testing.T, dataDir, name string) string {
	t.Helper()
	root := filepath.Join(dataDir, packageCacheDir, name)
	module := filepath.Join(root, "go", "modules", "example.com", "m@v1")
	if err := os.MkdirAll(module, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(module, "go.mod"), []byte("module m\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{module, filepath.Dir(module)} {
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = removeAllWritable(root) })
	return root
}

func assertCachesLeft(t *testing.T, dataDir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dataDir, packageCacheDir))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if len(got) != len(want) {
		t.Fatalf("caches left: want %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("caches left: want %v, got %v", want, got)
		}
	}
}

func TestRemoveAllWritableDoesNotFollowSymlinks(t *testing.T) {
	outside := t.TempDir()
	if err := os.Chmod(outside, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(outside, 0o700) })
	root := mkReadOnlyCache(t, t.TempDir(), "t1")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := removeAllWritable(root); err != nil {
		t.Fatalf("removeAllWritable: %v", err)
	}
	info, err := os.Stat(outside)
	if err != nil || info.Mode().Perm() != 0o555 {
		t.Fatalf("symlink target must be untouched: %v %v", info, err)
	}
}

func TestPackageCacheFollowsTaskLifecycle(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge"})
	accepted, _ := f.addTask(t, "Accepted", "a.txt", "a")
	refused, _ := f.addTask(t, "Refused", "b.txt", "b")
	deleted, _ := f.addTask(t, "Deleted", "c.txt", "c")
	kept, _ := f.addTask(t, "Kept", "d.txt", "d")
	for _, id := range []string{accepted, refused, deleted, kept} {
		mkReadOnlyCache(t, f.dataDir, id)
	}
	f.accept(t, accepted)
	if _, err := f.srv.runner.Cancel(refused, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.runner.DeleteTask(deleted); err != nil {
		t.Fatal(err)
	}
	f.srv.waitRebases()
	f.srv.runner.waitTasks()
	assertCachesLeft(t, f.dataDir, kept)
}

func TestStartupSweepsStalePackageCaches(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge"})
	kept, _ := f.addTask(t, "Kept", "a.txt", "a")
	refused, _ := f.addTask(t, "Refused", "b.txt", "b")
	if _, err := f.srv.store.CancelTask(refused); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{kept, refused, "t9999", discardedCachePrefix + "t1-1"} {
		mkReadOnlyCache(t, f.dataDir, name)
	}
	srv := NewServer(f.srv.store, "", f.dataDir, fstest.MapFS{})
	srv.runner.waitTasks()
	assertCachesLeft(t, f.dataDir, kept)
}

func TestPackageCacheWaitsForTheAgentToExit(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge"})
	id, _ := f.addTask(t, "Refused", "a.txt", "a")
	root := mkReadOnlyCache(t, f.dataDir, id)
	if _, err := f.srv.store.CancelTask(id); err != nil {
		t.Fatal(err)
	}
	r := f.srv.runner
	handle := &procHandle{done: make(chan struct{})}
	r.mu.Lock()
	r.procs[id] = handle
	r.mu.Unlock()
	r.releaseTaskCache(id)
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("cache must survive while the agent runs: %v", err)
	}
	r.mu.Lock()
	delete(r.procs, id)
	r.mu.Unlock()
	close(handle.done)
	r.waitTasks()
	assertCachesLeft(t, f.dataDir)
}
