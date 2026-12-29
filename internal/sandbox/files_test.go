package sandbox

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type entry struct {
	name string
	kind byte
	size int
	link string
}

func tarOf(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, e := range entries {
		if e.kind == 0 {
			e.kind = tar.TypeReg
		}
		must(t, w.WriteHeader(&tar.Header{Name: e.name, Typeflag: e.kind, Size: int64(e.size), Linkname: e.link, Mode: 0o4777, Uid: 0}))
		_, err := w.Write(bytes.Repeat([]byte("x"), e.size))
		must(t, err)
	}
	must(t, w.Close())
	return out.Bytes()
}

func artifactDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "artifacts")
	must(t, os.Mkdir(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "old.md"), []byte("old"), 0o644))
	return dir
}

func names(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	must(t, err)
	all := []string{}
	for _, e := range entries {
		all = append(all, e.Name())
	}
	return strings.Join(all, " ")
}

func TestUnpackKeepsPlainFilesAndRefusesTheRest(t *testing.T) {
	limits := Limits{Files: 20, FileBytes: 100, TotalBytes: 1000}
	dir := artifactDir(t)
	refused, err := unpack(bytes.NewReader(tarOf(t,
		entry{name: "./plan.md", size: 3},
		entry{name: "link.md", kind: tar.TypeSymlink, link: "/etc/passwd"},
		entry{name: "hard.md", kind: tar.TypeLink, link: "plan.md"},
		entry{name: "pipe", kind: tar.TypeFifo},
		entry{name: "dev", kind: tar.TypeChar},
		entry{name: "sub", kind: tar.TypeDir},
		entry{name: "../out.md", size: 1},
		entry{name: "/abs.md", size: 1},
		entry{name: "sub/deep.md", size: 1},
		entry{name: ".hidden", size: 1},
		entry{name: "..", size: 1},
		entry{name: "a\x1b[2Jb", size: 1},
		entry{name: "PLAN.md", size: 1},
		entry{name: "big.bin", size: 101},
		entry{name: "last.md", size: 1},
	)), dir, limits)
	must(t, err)
	if got := names(t, dir); got != "last.md plan.md" {
		t.Fatalf("files: %s", got)
	}
	if len(refused) != 13 {
		t.Fatalf("refused %d: %q", len(refused), refused)
	}
	info, err := os.Stat(filepath.Join(dir, "plan.md"))
	must(t, err)
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v", info.Mode())
	}
	if got := names(t, filepath.Dir(dir)); got != "artifacts" {
		t.Fatalf("beside the artifacts: %s", got)
	}
}

func TestUnpackStopsAtALimitAndKeepsTheLastCopy(t *testing.T) {
	limits := Limits{Files: 2, FileBytes: 600, TotalBytes: 1000}
	cases := map[string][]byte{
		"too many files": tarOf(t, entry{name: "a"}, entry{name: "b"}, entry{name: "c"}),
		"too large":      tarOf(t, entry{name: "a", size: 600}, entry{name: "b", size: 600}),
		"cut off":        tarOf(t, entry{name: "a", size: 600})[:700],
		"not an archive": bytes.Repeat([]byte("nonsense"), 200),
	}
	for name, stream := range cases {
		t.Run(name, func(t *testing.T) {
			dir := artifactDir(t)
			if _, err := unpack(bytes.NewReader(stream), dir, limits); err == nil {
				t.Fatal("no error")
			}
			if got := names(t, dir); got != "old.md" {
				t.Fatalf("files: %s", got)
			}
			if got := names(t, filepath.Dir(dir)); got != "artifacts" {
				t.Fatalf("beside the artifacts: %s", got)
			}
		})
	}
}

func TestCopyOutKillsAnEndlessStream(t *testing.T) {
	for name, block := range map[string][]byte{"zeros": make([]byte, 4096), "a file without end": tarOf(t, entry{name: "a", size: 10 << 10})[:4096]} {
		t.Run(name, func(t *testing.T) {
			f := newFakeTool()
			stopped := false
			f.onExec = func(ctx context.Context, call Call) error {
				for ctx.Err() == nil {
					if _, err := call.Stdout.Write(block); err != nil {
						stopped = true
						return err
					}
				}
				return ctx.Err()
			}
			dir := artifactDir(t)
			if _, err := openShellWith(f).CopyOut(context.Background(), boxName, "/x", dir, Limits{Files: 3, FileBytes: 1 << 20, TotalBytes: 1 << 20}); err == nil {
				t.Fatal("no error")
			}
			if !stopped || names(t, dir) != "old.md" {
				t.Fatalf("stopped=%v files=%s", stopped, names(t, dir))
			}
		})
	}
}

func TestExecOutputIsCapped(t *testing.T) {
	f := newFakeTool()
	f.onExec = func(ctx context.Context, call Call) error {
		for ctx.Err() == nil {
			if _, err := call.Stdout.Write(make([]byte, 32<<10)); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	_, _, err := openShellWith(f).Exec(context.Background(), boxName, nil, "yes")
	mustFail(t, err, "more than dispatch accepts")
}

func TestPackRefusesPathsOutsideTheHomeAndTooMuch(t *testing.T) {
	for _, name := range []string{"../x", "/etc/passwd", "a/../../x", ""} {
		if _, err := Pack(map[string]File{name: {}}); err == nil {
			t.Fatalf("%q was packed", name)
		}
	}
	_, err := Pack(map[string]File{"a": {Data: make([]byte, MaxFilesIn+1)}})
	mustFail(t, err, "larger than 2 MB")
}

func TestTheRunnerDropsTheSSHAgentAndKillsAtTheLimit(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent")
	var out bytes.Buffer
	must(t, OSRunner{}.Run(context.Background(), Call{Name: "sh", Args: []string{"-c", "cat; echo ${SSH_AUTH_SOCK:-none}"}, Stdin: strings.NewReader("in "), Stdout: &out}))
	if out.String() != "in none\n" {
		t.Fatalf("output %q", out.String())
	}
	err := OSRunner{}.Run(context.Background(), Call{Name: "sh", Args: []string{"-c", "printf 'Error:   \\303\\227 code: x, message: \"name\\n  too long\"\\n' >&2; exit 3"}, Stdout: io.Discard})
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 3 || exit.Stderr != `code: x, message: "name too long"` {
		t.Fatalf("error %#v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	mustFail(t, OSRunner{}.Run(ctx, Call{Name: "sleep", Args: []string{"30"}}), "did not answer in time")
}

func TestUnpackPreservesDirectoryAndUnchangedFiles(t *testing.T) {
	dir := artifactDir(t)
	samePath := filepath.Join(dir, "same.html")
	must(t, os.WriteFile(samePath, []byte("xxx"), 0o644))
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	must(t, os.Chtimes(samePath, past, past))
	dirBefore, err := os.Stat(dir)
	must(t, err)

	limits := Limits{Files: 10, FileBytes: 100, TotalBytes: 1000}
	_, err = unpack(bytes.NewReader(tarOf(t,
		entry{name: "same.html", size: 3},
		entry{name: "fresh.html", size: 5},
	)), dir, limits)
	must(t, err)

	dirAfter, err := os.Stat(dir)
	must(t, err)
	if !os.SameFile(dirBefore, dirAfter) {
		t.Fatal("unpack replaced the artifact directory inode")
	}
	sameAfter, err := os.Stat(samePath)
	must(t, err)
	if !sameAfter.ModTime().Equal(past) {
		t.Fatalf("unchanged file mtime changed: %v -> %v", past, sameAfter.ModTime())
	}
	if got := names(t, dir); got != "fresh.html same.html" {
		t.Fatalf("files: %s", got)
	}
}

func TestUnpackHandlesCaseRenameAndNonRegularCollisions(t *testing.T) {
	dir := artifactDir(t)
	must(t, os.WriteFile(filepath.Join(dir, "Board.html"), []byte("xxx"), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "Diff.html"), []byte("old"), 0o644))
	must(t, os.Mkdir(filepath.Join(dir, "dir-collision.html"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "dir-collision.html", "nested.txt"), []byte("nested"), 0o644))
	must(t, os.Symlink("/etc/passwd", filepath.Join(dir, "link-collision.html")))

	limits := Limits{Files: 10, FileBytes: 100, TotalBytes: 1000}
	_, err := unpack(bytes.NewReader(tarOf(t,
		entry{name: "board.html", size: 3},
		entry{name: "diff.html", size: 5},
		entry{name: "dir-collision.html", size: 4},
		entry{name: "link-collision.html", size: 2},
	)), dir, limits)
	must(t, err)

	if got := names(t, dir); got != "board.html diff.html dir-collision.html link-collision.html" {
		t.Fatalf("files: %s", got)
	}
	for name, want := range map[string]string{
		"board.html":          "xxx",
		"diff.html":           "xxxxx",
		"dir-collision.html":  "xxxx",
		"link-collision.html": "xx",
	} {
		info, err := os.Lstat(filepath.Join(dir, name))
		must(t, err)
		if !info.Mode().IsRegular() {
			t.Fatalf("%s is not a regular file: %v", name, info.Mode())
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		must(t, err)
		if string(data) != want {
			t.Fatalf("%s content = %q, want %q", name, data, want)
		}
	}
}

func TestToolStreamBidirectionalIO(t *testing.T) {
	s, err := (tool{name: "sh", runner: OSRunner{}}).stream(context.Background(), "-c", `while IFS= read -r line; do printf 'echo:%s\n' "$line"; done`)
	must(t, err)
	if _, err := io.WriteString(s, "hello\n"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	n, err := s.Read(buf)
	if err != nil || string(buf[:n]) != "echo:hello\n" {
		t.Fatalf("read %q, %v", buf[:n], err)
	}
	must(t, s.Close())
}
