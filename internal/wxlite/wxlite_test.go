package wxlite

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// sample 是一份典型的配置: handleFinder 与 handleFinderLive 都是 true, 还有别的各种值。
const sample = `{
  "version": "1.0.3",
  "featureSwitch": {
    "handleFinderLive": true,
    "handleFinder" :  true,
    "enableOther": false
  },
  "list": [1, 2.5, "a", null],
  "nested": {"handleFinderNote": "true", "k": {"deep": [true]}}
}
`

// sampleOff 是 sample 只把 handleFinder 那一处改成 false 后的样子。
var sampleOff = strings.Replace(sample, `"handleFinder" :  true`, `"handleFinder" :  false`, 1)

// configRel 是一个账号、资源包、资源版本下配置文件的相对路径。
func configRel(account, pkg, version string) string {
	return filepath.Join(account, "xworker", "liteapp", "local", "packages", pkg, "engineConfig", version, "dist", "engineConfig.json")
}

// writeConfig 在 users 下造出配置文件, 返回它的路径。
func writeConfig(t *testing.T, users, rel, content string) string {
	t.Helper()
	p := filepath.Join(users, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	return p
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// dirs 返回一对临时的账号目录与备份目录。
func dirs(t *testing.T) (users, backup string) {
	root := t.TempDir()
	return filepath.Join(root, "users"), filepath.Join(root, "data", BackupDir)
}

// noTempFiles 确认配置文件所在的目录里只剩配置文件本身。
func noTempFiles(t *testing.T, p string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(p))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != filepath.Base(p) {
			t.Errorf("left behind %s", e.Name())
		}
	}
}

func noBackup(t *testing.T, backup string) {
	t.Helper()
	if _, err := os.Stat(backup); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("backup dir exists or unreadable: %v", err)
	}
}

func TestFixTurnsOffHandleFinder(t *testing.T) {
	users, backup := dirs(t)
	rel := configRel("wxid_abc", "pkg1", "1.0.3")
	p := writeConfig(t, users, rel, sample)

	res := Fix(users, backup)
	if res.Checked != 1 || len(res.Changed) != 1 || len(res.Failed) != 0 || len(res.Skipped) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if res.Changed[0].Path != p || res.Changed[0].Backup != filepath.Join(backup, rel) {
		t.Errorf("change: %+v", res.Changed[0])
	}
	got := readFile(t, p)
	if got != sampleOff {
		t.Fatalf("content:\n%s\nwant:\n%s", got, sampleOff)
	}
	// 与原文逐字节比较: 只有 true 换成 false 的那一处不同。
	i := strings.Index(sample, `"handleFinder" :  true`) + len(`"handleFinder" :  `)
	if sample[:i] != got[:i] || sample[i+len("true"):] != got[i+len("false"):] || got[i:i+len("false")] != "false" {
		t.Error("bytes other than the one value changed")
	}
	var doc struct {
		FeatureSwitch map[string]any `json:"featureSwitch"`
	}
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.FeatureSwitch["handleFinder"] != false || doc.FeatureSwitch["handleFinderLive"] != true {
		t.Errorf("featureSwitch: %v", doc.FeatureSwitch)
	}
	if b := readFile(t, filepath.Join(backup, rel)); b != sample {
		t.Errorf("backup:\n%s", b)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != 0o640 {
			t.Errorf("mode: %v %v", info.Mode(), err)
		}
	}
	noTempFiles(t, p)

	// 再查一次: 已经是 false, 不再改。
	if res := Fix(users, backup); res.Checked != 1 || len(res.Changed)+len(res.Failed)+len(res.Skipped) != 0 {
		t.Errorf("second run: %+v", res)
	}
}

// handleFinderLive 是另一个开关, 无论在前在后都不受影响。
func TestFixLeavesHandleFinderLive(t *testing.T) {
	users, backup := dirs(t)
	before := writeConfig(t, users, configRel("a", "p", "1"), `{"featureSwitch":{"handleFinderLive":true,"handleFinder":true}}`)
	after := writeConfig(t, users, configRel("a", "p", "2"), `{"featureSwitch":{"handleFinder":true,"handleFinderLive":true}}`)
	liveOnly := writeConfig(t, users, configRel("a", "p", "3"), `{"featureSwitch":{"handleFinder":false,"handleFinderLive":true}}`)

	res := Fix(users, backup)
	if res.Checked != 3 || len(res.Changed) != 2 || len(res.Failed)+len(res.Skipped) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if got := readFile(t, before); got != `{"featureSwitch":{"handleFinderLive":true,"handleFinder":false}}` {
		t.Errorf("live first: %s", got)
	}
	if got := readFile(t, after); got != `{"featureSwitch":{"handleFinder":false,"handleFinderLive":true}}` {
		t.Errorf("live after: %s", got)
	}
	if got := readFile(t, liveOnly); got != `{"featureSwitch":{"handleFinder":false,"handleFinderLive":true}}` {
		t.Errorf("live only: %s", got)
	}
	if _, err := os.Stat(filepath.Join(backup, configRel("a", "p", "3"))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("file that was already false was backed up: %v", err)
	}
}

func TestFixAlreadyFalse(t *testing.T) {
	users, backup := dirs(t)
	content := `{"featureSwitch": {"handleFinder": false, "handleFinderLive": true}}`
	p := writeConfig(t, users, configRel("a", "p", "1"), content)
	info, _ := os.Stat(p)

	res := Fix(users, backup)
	if res.Checked != 1 || len(res.Changed)+len(res.Failed)+len(res.Skipped) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if got := readFile(t, p); got != content {
		t.Errorf("content changed: %s", got)
	}
	if now, _ := os.Stat(p); !now.ModTime().Equal(info.ModTime()) {
		t.Error("file was rewritten")
	}
	noBackup(t, backup)
}

// 缺键、类型不对、JSON 坏了: 都不改, 不备份, 记为跳过。
func TestFixSkipsUnexpectedContent(t *testing.T) {
	cases := map[string]string{
		"no featureSwitch":        `{"other": {"handleFinder": true}}`,
		"featureSwitch not obj":   `{"featureSwitch": [true], "handleFinder": true}`,
		"featureSwitch null":      `{"featureSwitch": null}`,
		"no handleFinder":         `{"featureSwitch": {"handleFinderLive": true}}`,
		"string":                  `{"featureSwitch": {"handleFinder": "true"}}`,
		"number":                  `{"featureSwitch": {"handleFinder": 1}}`,
		"null":                    `{"featureSwitch": {"handleFinder": null}}`,
		"top level array":         `[{"featureSwitch": {"handleFinder": true}}]`,
		"broken json":             `{"featureSwitch": {"handleFinder": true,}`,
		"truncated":               `{"featureSwitch": {"handleFinder": true`,
		"trailing garbage":        `{"featureSwitch": {"handleFinder": true}} x`,
		"empty":                   ``,
		"two matches":             `{"featureSwitch": {"handleFinder": true}, "copy": {"handleFinder" : true}}`,
		"duplicate key":           `{"featureSwitch": {"handleFinder": true, "handleFinder": true}}`,
		"escaped key, no match":   `{"featureSwitch": {"handle\u0046inder": true}}`,
		"match in another object": `{"featureSwitch": {"handle\u0046inder": true}, "copy": {"handleFinder": true}}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			users, backup := dirs(t)
			p := writeConfig(t, users, configRel("a", "p", "1"), content)
			res := Fix(users, backup)
			if res.Checked != 1 || len(res.Skipped) != 1 || len(res.Changed)+len(res.Failed) != 0 {
				t.Fatalf("result: %+v", res)
			}
			t.Logf("skipped: %v", res.Skipped[0].Err)
			if got := readFile(t, p); got != content {
				t.Errorf("content changed: %s", got)
			}
			noBackup(t, backup)
			noTempFiles(t, p)
		})
	}
}

// 带 UTF-8 BOM 的文件: 去掉 BOM 再解析, 写回时保留 BOM; 备份是原样的字节。
func TestFixKeepsBOM(t *testing.T) {
	users, backup := dirs(t)
	rel := configRel("a", "p", "1")
	p := writeConfig(t, users, rel, "\xEF\xBB\xBF"+sample)

	res := Fix(users, backup)
	if len(res.Changed) != 1 || len(res.Failed)+len(res.Skipped) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if got := readFile(t, p); got != "\xEF\xBB\xBF"+sampleOff {
		t.Errorf("content: %q", got)
	}
	if b := readFile(t, filepath.Join(backup, rel)); b != "\xEF\xBB\xBF"+sample {
		t.Errorf("backup: %q", b)
	}
}

// 同一文件只备份一次: 微信重新下发配置后再改, 备份仍是最早的原件。
func TestFixBacksUpOnce(t *testing.T) {
	users, backup := dirs(t)
	rel := configRel("a", "p", "1")
	p := writeConfig(t, users, rel, sample)
	if res := Fix(users, backup); len(res.Changed) != 1 {
		t.Fatalf("first: %+v", res)
	}
	second := strings.Replace(sample, `"1.0.3"`, `"1.0.4"`, 1)
	if err := os.WriteFile(p, []byte(second), 0o640); err != nil {
		t.Fatal(err)
	}
	if res := Fix(users, backup); len(res.Changed) != 1 {
		t.Fatalf("second: %+v", res)
	}
	if got := readFile(t, p); !strings.Contains(got, `"1.0.4"`) || !strings.Contains(got, `"handleFinder" :  false`) {
		t.Errorf("content: %s", got)
	}
	if b := readFile(t, filepath.Join(backup, rel)); b != sample {
		t.Errorf("backup was overwritten:\n%s", b)
	}
}

// 每个账号、每个资源包、每个资源版本都处理; 不在约定位置的同名文件不动。
func TestFixAllAccountsAndVersions(t *testing.T) {
	users, backup := dirs(t)
	changed := []string{
		configRel("wxid_a", "pkg1", "1.0.0"),
		configRel("wxid_a", "pkg1", "1.0.1"),
		configRel("wxid_a", "pkg2", "2.0.0"),
		configRel("wxid_b", "pkg1", "1.0.0"),
	}
	for _, rel := range changed {
		writeConfig(t, users, rel, sample)
	}
	off := writeConfig(t, users, configRel("wxid_b", "pkg1", "0.9.0"), sampleOff)
	elsewhere := []string{
		filepath.Join("wxid_a", "xworker", "liteapp", "local", "packages", "pkg1", "engineConfig", "1.0.0", "engineConfig.json"),
		filepath.Join("wxid_a", "xworker", "liteapp", "remote", "packages", "pkg1", "engineConfig", "1.0.0", "dist", "engineConfig.json"),
		filepath.Join("wxid_a", "engineConfig.json"),
	}
	for _, rel := range elsewhere {
		writeConfig(t, users, rel, sample)
	}

	res := Fix(users, backup)
	if res.Checked != len(changed)+1 || len(res.Changed) != len(changed) || len(res.Failed)+len(res.Skipped) != 0 {
		t.Fatalf("result: %+v", res)
	}
	for _, rel := range changed {
		if got := readFile(t, filepath.Join(users, rel)); got != sampleOff {
			t.Errorf("%s not changed", rel)
		}
		if b := readFile(t, filepath.Join(backup, rel)); b != sample {
			t.Errorf("%s backup: %s", rel, b)
		}
	}
	if got := readFile(t, off); got != sampleOff {
		t.Errorf("already-false file changed: %s", got)
	}
	for _, rel := range elsewhere {
		if got := readFile(t, filepath.Join(users, rel)); got != sample {
			t.Errorf("%s outside the pattern was changed", rel)
		}
	}
}

// 只读文件: 报告失败与原因, 原文件不变, 不备份, 不留下临时文件。
func TestFixReadOnlyFile(t *testing.T) {
	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		t.Skip("root can write read-only files")
	}
	users, backup := dirs(t)
	p := writeConfig(t, users, configRel("a", "p", "1"), sample)
	if err := os.Chmod(p, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o644) })

	res := Fix(users, backup)
	if res.Checked != 1 || len(res.Failed) != 1 || len(res.Changed)+len(res.Skipped) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if res.Failed[0].Path != p || res.Failed[0].Reason() == "" {
		t.Errorf("failure: %+v %q", res.Failed[0], res.Failed[0].Reason())
	}
	if !errors.Is(res.Failed[0].Err, fs.ErrPermission) {
		t.Errorf("error: %v", res.Failed[0].Err)
	}
	if got := readFile(t, p); got != sample {
		t.Errorf("content changed: %s", got)
	}
	noBackup(t, backup)
	noTempFiles(t, p)
}

// 备份不成时不改。
func TestFixNeedsBackup(t *testing.T) {
	users, backup := dirs(t)
	p := writeConfig(t, users, configRel("a", "p", "1"), sample)
	// 备份目录的位置被一个文件占着, 建不出目录。
	if err := os.MkdirAll(filepath.Dir(backup), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	res := Fix(users, backup)
	if len(res.Failed) != 1 || len(res.Changed) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if r := res.Failed[0].Reason(); !strings.Contains(r, "备份") && !strings.Contains(r, "back up") {
		t.Errorf("reason: %q", r)
	}
	if got := readFile(t, p); got != sample {
		t.Errorf("content changed: %s", got)
	}
	noTempFiles(t, p)
}

// 不适用的情况: 没有目录、目录不存在、没有文件, 都什么都不做。
func TestFixNotApplicable(t *testing.T) {
	users, backup := dirs(t)
	for _, res := range []Result{
		Fix("", backup),
		Fix(users, ""),
		Fix(users, backup), // users 不存在
	} {
		if res.Checked != 0 || len(res.Changed)+len(res.Failed)+len(res.Skipped) != 0 {
			t.Errorf("result: %+v", res)
		}
	}
	noBackup(t, backup)
}

// UsersDir 只拼出路径, 不读目录; macOS 上把用户主目录换成临时目录, 不碰真实的微信数据。
func TestUsersDir(t *testing.T) {
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", `C:\Users\u\AppData\Roaming`)
		if want := `C:\Users\u\AppData\Roaming\Tencent\xwechat\radium\users`; UsersDir() != want {
			t.Errorf("UsersDir: %q", UsersDir())
		}
	case "darwin":
		home := t.TempDir()
		t.Setenv("HOME", home)
		if want := macUsersDir(home); UsersDir() != want {
			t.Errorf("UsersDir: %q, want %q", UsersDir(), want)
		}
	default:
		if UsersDir() != "" {
			t.Errorf("UsersDir on %s: %q", runtime.GOOS, UsersDir())
		}
	}
}

func TestMacUsersDir(t *testing.T) {
	const want = "/Users/u/Library/Containers/com.tencent.xinWeChat/Data/Documents/app_data/radium/users"
	if got := filepath.ToSlash(macUsersDir("/Users/u")); got != want {
		t.Errorf("macUsersDir = %q", got)
	}
	if got := macUsersDir(""); got != "" {
		t.Errorf("macUsersDir(\"\") = %q", got)
	}
}

// Mac 微信的账号目录在用户主目录下的容器里, users 以下的结构与 Windows 相同, 同样能找到并改好。
func TestFixMacLayout(t *testing.T) {
	root := t.TempDir()
	users := macUsersDir(filepath.Join(root, "home"))
	backup := filepath.Join(root, "data", BackupDir)
	rel := configRel("wxid_mac_1a2b", "ilinkres_uzhblidb", "18")
	content := `{"featureSwitch":{"handleFinder":true,"handleFinderLive":true}}`
	p := writeConfig(t, users, rel, content)

	res := Fix(users, backup)
	if res.Checked != 1 || len(res.Changed) != 1 || len(res.Failed)+len(res.Skipped) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if got := readFile(t, p); got != `{"featureSwitch":{"handleFinder":false,"handleFinderLive":true}}` {
		t.Errorf("content: %s", got)
	}
	if b := readFile(t, filepath.Join(backup, rel)); b != content {
		t.Errorf("backup: %s", b)
	}
}

// users 目录本身读不出来 (如 macOS 没有允许访问其他 App 的数据): 记为没改成, 写进日志, 不备份。
func TestFixUnreadableUsersDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod can't make a directory unreadable on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can read any directory")
	}
	users, backup := dirs(t)
	p := writeConfig(t, users, configRel("a", "p", "1"), sample)
	if err := os.Chmod(users, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(users, 0o755) })

	res := Fix(users, backup)
	if res.Checked != 0 || len(res.Failed) != 1 || len(res.Changed)+len(res.Skipped) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if f := res.Failed[0]; f.Path != users || !errors.Is(f.Err, fs.ErrPermission) || f.Reason() == "" {
		t.Errorf("failure: %+v %q", f, f.Reason())
	}
	var buf bytes.Buffer
	res.Log(func(format string, args ...any) { fmt.Fprintf(&buf, format+"\n", args...) })
	if !strings.Contains(buf.String(), "failed 1") || !strings.Contains(buf.String(), "failed: "+users) {
		t.Errorf("log:\n%s", buf.String())
	}
	noBackup(t, backup)
	if err := os.Chmod(users, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, p); got != sample {
		t.Errorf("content changed: %s", got)
	}
}

// macOS 的隐私保护拒绝访问 (EPERM) 时, 原因里说明可能是没有允许访问其他 App 的数据; 其它系统,
// 以及普通的权限不足 (EACCES), 仍是一般的权限原因。
func TestReasonPermission(t *testing.T) {
	wrap := func(errno syscall.Errno) error {
		return fmt.Errorf("open for writing: %w", &fs.PathError{Op: "open", Path: "x", Err: errno})
	}
	denied := Problem{Path: "x", Err: wrap(syscall.EPERM)}.Reason()
	if runtime.GOOS == "darwin" {
		if !strings.Contains(denied, "其他 App") {
			t.Errorf("EPERM on macOS: %q", denied)
		}
	} else if strings.Contains(denied, "其他 App") {
		t.Errorf("EPERM on %s: %q", runtime.GOOS, denied)
	}
	if r := (Problem{Path: "x", Err: wrap(syscall.EACCES)}).Reason(); !strings.Contains(r, "没有访问权限") {
		t.Errorf("EACCES: %q", r)
	}
	if r := (Problem{Path: "x", Err: backupError{wrap(syscall.EPERM)}}).Reason(); !strings.HasPrefix(r, "没能备份原文件") {
		t.Errorf("backup: %q", r)
	}
}

// 没有配置文件、也没有没改成的时不记日志; 有时先记一行概况, 再逐个记下。
func TestResultLog(t *testing.T) {
	var buf bytes.Buffer
	logf := func(format string, args ...any) { fmt.Fprintf(&buf, format+"\n", args...) }
	Result{}.Log(logf)
	if buf.Len() != 0 {
		t.Errorf("logged with no files: %s", buf.String())
	}
	Result{Failed: []Problem{{Path: "users", Err: errors.New("denied")}}}.Log(logf)
	if !strings.Contains(buf.String(), "checked 0") || !strings.Contains(buf.String(), "failed: users: denied") {
		t.Errorf("unreadable users dir not logged: %s", buf.String())
	}
	buf.Reset()
	Result{Checked: 2}.Log(logf)
	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Errorf("want one line, got %d: %s", n, buf.String())
	}
	buf.Reset()
	Result{
		Checked: 3,
		Changed: []Change{{Path: "a", Backup: "b"}},
		Failed:  []Problem{{Path: "c", Err: errors.New("denied")}},
		Skipped: []Problem{{Path: "d", Err: unexpected("no featureSwitch")}},
	}.Log(logf)
	for _, want := range []string{"checked 3", "-> false: a", "failed: c: denied", "skipped: d: no featureSwitch"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, buf.String())
		}
	}
}
