package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func neverStop() bool { return false }

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newDependenciesFixture : dépôt avec des dépendances ignorées, une tâche.
func newDependenciesFixture(t *testing.T) (*deliveryFixture, Task) {
	t.Helper()
	f := newDeliveryFixture(t, Delivery{Mode: "merge"})
	writeTestFile(t, filepath.Join(f.repo, ".gitignore"), "node_modules/\n/vendor/\n")
	writeTestFile(t, filepath.Join(f.repo, "packages/a/a.txt"), "a")
	runTestGit(t, f.repo, "add", "-A")
	runTestGit(t, f.repo, "commit", "-m", "chore: ignore dependencies")
	writeTestFile(t, filepath.Join(f.repo, "vendor/lib/lib.php"), "original")
	writeTestFile(t, filepath.Join(f.repo, "packages/a/node_modules/dep/index.js"), "dep")
	writeTestFile(t, filepath.Join(f.repo, "packages/a/node_modules/.cache/x"), "cache")
	if err := os.Symlink(filepath.Join(f.repo, "packages/a"), filepath.Join(f.repo, "vendor/linked")); err != nil {
		t.Fatal(err)
	}
	on := true
	var err error
	if f.project, err = f.srv.store.SetProjectReuse(f.project.ID, &on, nil); err != nil {
		t.Fatal(err)
	}
	id, _ := f.addTask(t, "Deps", "b.txt", "b")
	task, _ := f.srv.store.GetTask(id)
	return f, task
}

func TestSeedDependenciesCopiesIntoTheWorktree(t *testing.T) {
	f, task := newDependenciesFixture(t)
	before := WorkFingerprint(task.WorktreeDir, task.Base)
	got := seedDependencies(f.dataDir, f.project, f.project.Repos[0], task.WorktreeDir, neverStop)
	if strings.Join(got, ",") != "packages/a/node_modules,vendor" {
		t.Fatalf("seeded: %v", got)
	}
	lib := filepath.Join(task.WorktreeDir, "vendor/lib/lib.php")
	writeTestFile(t, lib, "changed by the agent")
	if data, _ := os.ReadFile(filepath.Join(f.repo, "vendor/lib/lib.php")); string(data) != "original" {
		t.Fatalf("the source must never change, got %q", data)
	}
	if _, err := os.Stat(filepath.Join(task.WorktreeDir, "packages/a/node_modules/.cache")); !os.IsNotExist(err) {
		t.Fatal("tool caches must not be copied")
	}
	if link, _ := os.Readlink(filepath.Join(task.WorktreeDir, "vendor/linked")); link != filepath.Join(task.WorktreeDir, "packages/a") {
		t.Fatalf("absolute link must point into the worktree, got %q", link)
	}
	if after := WorkFingerprint(task.WorktreeDir, task.Base); after != before {
		t.Fatal("dependencies must stay out of the diff")
	}
	// Effacé par l'agent : ne revient pas.
	_ = os.RemoveAll(filepath.Join(task.WorktreeDir, "vendor"))
	seedDependencies(f.dataDir, f.project, f.project.Repos[0], task.WorktreeDir, neverStop)
	if _, err := os.Stat(filepath.Join(task.WorktreeDir, "vendor")); !os.IsNotExist(err) {
		t.Fatal("a directory removed by the agent must not come back")
	}
}

func TestSeedDependenciesStaysOutWhenItShould(t *testing.T) {
	f, task := newDependenciesFixture(t)
	repo := f.project.Repos[0]
	off := f.project
	off.ReuseDependencies = false
	if got := seedDependencies(f.dataDir, off, repo, task.WorktreeDir, neverStop); got != nil {
		t.Fatalf("option off: %v", got)
	}
	if got := seedDependencies(f.dataDir, f.project, repo, task.WorktreeDir, func() bool { return true }); got != nil {
		t.Fatalf("stopped: %v", got)
	}
	err := placeDependencyDir(f.dataDir, f.repo, task.WorktreeDir, "vendor", func() bool { return true })
	if !errors.Is(err, errCopyStopped) {
		t.Fatalf("errCopyStopped expected, got %v", err)
	}
	// Branche qui n'ignore pas vendor, et parent remplacé par un lien sortant.
	writeTestFile(t, filepath.Join(task.WorktreeDir, ".gitignore"), "node_modules/\n!/vendor/\n")
	outside := t.TempDir()
	_ = os.RemoveAll(filepath.Join(task.WorktreeDir, "packages/a"))
	if err := os.Symlink(outside, filepath.Join(task.WorktreeDir, "packages/a")); err != nil {
		t.Fatal(err)
	}
	if got := seedDependencies(f.dataDir, f.project, repo, task.WorktreeDir, neverStop); got != nil {
		t.Fatalf("nothing should be copied, got %v", got)
	}
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Fatal("nothing must be written through a symlink")
	}
	if left, _ := os.ReadDir(depsRoot(f.dataDir)); len(left) != 0 {
		t.Fatalf("staging must be cleaned, got %v", left)
	}
}

func TestDependenciesAreReleasedOnceTheTaskIsSettled(t *testing.T) {
	f, task := newDependenciesFixture(t)
	r := f.srv.runner
	if note := r.seedTaskDependencies(task, f.project, neverStop); !strings.Contains(note, "vendor") {
		t.Fatalf("note: %q", note)
	}
	vendor := filepath.Join(task.WorktreeDir, "vendor")
	busy := true
	r.worktreeBusy = func(string) bool { return busy }
	if _, err := r.Cancel(task.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(vendor); err != nil {
		t.Fatal("a running preview keeps its dependencies")
	}
	busy = false
	r.sweepDependencies()
	r.waitTasks()
	if _, err := os.Stat(vendor); !os.IsNotExist(err) {
		t.Fatal("settled task must free its dependencies")
	}
	if _, err := os.Stat(filepath.Join(f.repo, "vendor/lib/lib.php")); err != nil {
		t.Fatal("the source must survive")
	}
	if left, _ := os.ReadDir(depsRoot(f.dataDir)); len(left) != 0 {
		t.Fatalf("nothing should be left, got %v", left)
	}
}

func TestReleaseDependenciesNeverFollowsSymlinks(t *testing.T) {
	f, task := newDependenciesFixture(t)
	seedDependencies(f.dataDir, f.project, f.project.Repos[0], task.WorktreeDir, neverStop)
	outside := t.TempDir()
	writeTestFile(t, filepath.Join(outside, "node_modules/keep"), "x")
	_ = os.RemoveAll(filepath.Join(task.WorktreeDir, "packages/a"))
	if err := os.Symlink(outside, filepath.Join(task.WorktreeDir, "packages/a")); err != nil {
		t.Fatal(err)
	}
	for _, p := range releaseDependencies(f.dataDir, task.WorktreeDir) {
		_ = removeAllWritable(p)
	}
	if _, err := os.Stat(filepath.Join(outside, "node_modules/keep")); err != nil {
		t.Fatal("nothing outside the worktree may be removed")
	}
}

func TestSharedCacheLiftsDownloadsOnly(t *testing.T) {
	dir := t.TempDir()
	project := Project{ID: "p1", PermissionProfiles: []string{"go"}, SharedCache: true}
	envs := map[string]map[string]string{}
	for _, id := range []string{"t1", "t2"} {
		rt, err := preparePermissionRuntime(dir, Task{ID: id}, project)
		if err != nil {
			t.Fatal(err)
		}
		if len(rt.WritableDirs) != 2 {
			t.Fatalf("task and shared caches expected, got %v", rt.WritableDirs)
		}
		envs[id] = environmentMap(rt.Env)
	}
	if envs["t1"]["GOMODCACHE"] != envs["t2"]["GOMODCACHE"] {
		t.Fatal("downloads must be shared")
	}
	if envs["t1"]["GOBIN"] == envs["t2"]["GOBIN"] {
		t.Fatal("binaries must stay per task")
	}
}

func TestSharedCacheSurvivesStartupOnlyWhileEnabled(t *testing.T) {
	f := newDeliveryFixture(t, Delivery{Mode: "merge"})
	on, off := true, false
	if _, err := f.srv.store.SetProjectReuse(f.project.ID, nil, &on); err != nil {
		t.Fatal(err)
	}
	name := sharedCachePrefix + f.project.ID
	mkReadOnlyCache(t, f.dataDir, name)
	mkReadOnlyCache(t, f.dataDir, sharedCachePrefix+"gone")
	f.srv.runner.sweepPackageCaches()
	f.srv.runner.waitTasks()
	assertCachesLeft(t, f.dataDir, name)
	_, _ = f.srv.store.SetProjectReuse(f.project.ID, nil, &off)
	f.srv.runner.sweepPackageCaches()
	f.srv.runner.waitTasks()
	assertCachesLeft(t, f.dataDir)
}

// Mesure sur un vrai répertoire : SILLAGE_BENCH_DEPS=/chemin/vendor go test -bench Dependency
func BenchmarkDependencyCopy(b *testing.B) {
	src := os.Getenv("SILLAGE_BENCH_DEPS")
	if src == "" {
		b.Skip("SILLAGE_BENCH_DEPS not set")
	}
	for i := 0; i < b.N; i++ {
		dst := filepath.Join(b.TempDir(), "d")
		if err := copyDependencyTree(src, dst, filepath.Dir(src), b.TempDir(), neverStop); err != nil {
			b.Fatal(err)
		}
	}
}
