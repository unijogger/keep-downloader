// Package wxlite 检查并在需要时修改 Windows 与 macOS 微信的 LiteApp 配置。
//
// Windows 微信 4.2 上, 账号配置 featureSwitch.handleFinder 为 true 时, 视频号改用本机的资源包渲染,
// 页面和脚本不再经过代理, 视频号适配器的注入因此失效。把它改为 false、重启微信后, 视频号回到经过
// 代理的网页通路。Mac 微信 4.2.1 的账号目录下有同样的配置文件, 结构与 Windows 相同; 在 Mac 上改为
// false 后视频号是否回到网页通路, 尚未实测。见 docs/maintenance.md 第 2.2 节。
//
// 只改这一个值, 其余字节一律不动; 内容不合预期时宁可不改。写之前把原文件备份到数据目录, 同一文件
// 只备份一次, 留下最早的原件。
package wxlite

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"syscall"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// BackupDir 是数据目录下存放原配置文件的子目录, 其中按配置文件在账号目录下的相对路径存放。
const BackupDir = "wechat-backup"

// pattern 是配置文件在账号目录下的位置, 每个账号、每个资源包、每个资源版本各有一份:
// <账号目录>/xworker/liteapp/local/packages/<资源包>/engineConfig/<资源版本>/dist/engineConfig.json。
const pattern = "*/xworker/liteapp/local/packages/*/engineConfig/*/dist/engineConfig.json"

// handleFinderTrue 在原文里找要改的那一处。键名带引号且完整, 不会匹配 handleFinderLive。
var handleFinderTrue = regexp.MustCompile(`"handleFinder"\s*:\s*true`)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// UsersDir 返回微信存放各账号数据的目录, 各账号目录下的结构在 Windows 与 macOS 上相同:
//   - Windows: %APPDATA%\Tencent\xwechat\radium\users
//   - macOS: ~/Library/Containers/com.tencent.xinWeChat/Data/Documents/app_data/radium/users
//
// Linux 返回空串, 表示不适用。
func UsersDir() string {
	switch runtime.GOOS {
	case "windows":
		appData := os.Getenv("APPDATA")
		if appData == "" {
			return ""
		}
		return filepath.Join(appData, "Tencent", "xwechat", "radium", "users")
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		return macUsersDir(home)
	}
	return ""
}

// macUsersDir 是用户主目录 home 下 Mac 微信存放各账号数据的目录。Mac 微信运行在沙盒里, 数据在它的
// 容器目录中。home 为空时返回空串。
func macUsersDir(home string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(home, "Library", "Containers", "com.tencent.xinWeChat", "Data", "Documents", "app_data", "radium", "users")
}

// Result 是一次检查的结果。
type Result struct {
	Checked int       // 找到的配置文件数
	Changed []Change  // 已把 handleFinder 改为 false 的文件
	Failed  []Problem // 需要改却没改成的文件, 以及读不出来的文件或 users 目录
	Skipped []Problem // 内容不合预期、为稳妥没有动的文件
}

// Change 是改过的一个文件。
type Change struct {
	Path   string
	Backup string // 原文件的备份; 已有备份时是那一份
}

// Problem 是没有改的一个文件 (或读不出来的 users 目录) 及原因。
type Problem struct {
	Path string
	Err  error // 完整的错误, 写日志用
}

// unexpected 表示内容不合预期, 为稳妥没有动这个文件。它不算失败: 退出微信再试也不会变。
type unexpected string

func (u unexpected) Error() string { return string(u) }

// backupError 表示没能备份原文件, 因此没有改。
type backupError struct{ err error }

func (b backupError) Error() string { return "backup: " + b.err.Error() }
func (b backupError) Unwrap() error { return b.err }

// Fix 检查 usersDir 下每个账号、每个资源版本的 engineConfig.json, 把 featureSwitch.handleFinder 从
// true 改为 false, 改之前把原文件备份到 backupDir 下。usersDir 或 backupDir 为空时什么都不做;
// usersDir 不存在时找不到文件, 也什么都不做; usersDir 没有权限读时记为没改成。同一组目录不要同时
// 调用两次。
func Fix(usersDir, backupDir string) Result {
	var res Result
	if usersDir == "" || backupDir == "" {
		return res
	}
	// fs.Glob 遇到读不出的目录不报错, 只当里面没有文件。usersDir 本身没有权限读 (如 macOS 没有允许
	// 访问其他 App 的数据) 时要报告为没改成, 不然侧栏与日志都不会提起。
	if _, err := os.ReadDir(usersDir); errors.Is(err, fs.ErrPermission) {
		res.Failed = append(res.Failed, Problem{Path: usersDir, Err: fmt.Errorf("read: %w", err)})
		return res
	}
	// 用 DirFS 匹配相对路径, usersDir 里的 [ 等字符不会被当成通配符。
	matches, err := fs.Glob(os.DirFS(usersDir), pattern)
	if err != nil { // 只有模式本身写错时才会出错
		return res
	}
	for _, rel := range matches {
		res.Checked++
		path := filepath.Join(usersDir, filepath.FromSlash(rel))
		backup := filepath.Join(backupDir, filepath.FromSlash(rel))
		changed, err := fixFile(path, backup)
		var skip unexpected
		switch {
		case errors.As(err, &skip):
			res.Skipped = append(res.Skipped, Problem{Path: path, Err: err})
		case err != nil:
			res.Failed = append(res.Failed, Problem{Path: path, Err: err})
		case changed:
			res.Changed = append(res.Changed, Change{Path: path, Backup: backup})
		}
	}
	return res
}

// fixFile 处理一个配置文件, 返回是否改了。handleFinder 已经是 false 时不改, 也不算问题。
func fixFile(path, backup string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, fmt.Errorf("read: %w", err)
	}
	if !info.Mode().IsRegular() {
		return false, unexpected("not a regular file")
	}
	orig, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read: %w", err)
	}
	body, hasBOM := bytes.CutPrefix(orig, utf8BOM)
	doc, sw, err := parse(body)
	if err != nil {
		return false, err
	}
	switch v, ok := sw["handleFinder"]; {
	case !ok:
		return false, unexpected("featureSwitch has no handleFinder")
	case v == false:
		return false, nil
	case v != true:
		return false, unexpected(fmt.Sprintf("featureSwitch.handleFinder is %s, not a boolean", jsonText(v)))
	}

	// 在原文里只换掉这一处的 true, 其余字节不动。找到的不是恰好一处时不改。
	locs := handleFinderTrue.FindAllIndex(body, -1)
	if len(locs) != 1 {
		return false, unexpected(fmt.Sprintf(`found %d matches of "handleFinder": true, expected exactly 1`, len(locs)))
	}
	end := locs[0][1]
	edited := make([]byte, 0, len(body)+1)
	edited = append(edited, body[:end-len("true")]...)
	edited = append(edited, "false"...)
	edited = append(edited, body[end:]...)

	// 改后重新解析: 除 featureSwitch.handleFinder 变为 false 外, 必须与原内容完全相同。
	doc2, sw2, err := parse(edited)
	if err != nil || sw2["handleFinder"] != false {
		return false, unexpected("the edited text doesn't set featureSwitch.handleFinder to false")
	}
	sw2["handleFinder"] = true
	if !reflect.DeepEqual(doc, doc2) {
		return false, unexpected("the edited text changes more than featureSwitch.handleFinder")
	}

	out := edited
	if hasBOM {
		out = append(append([]byte{}, utf8BOM...), edited...)
	}
	// 先确认原文件能写: 只读或被占用的文件在这里就报告失败, 不备份也不留下临时文件。
	// macOS 与 Linux 上改名只看目录的权限, 能替换只读文件, 所以不能只靠最后的改名来发现。
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false, fmt.Errorf("open for writing: %w", err)
	}
	_ = f.Close()
	if err := backupOnce(backup, orig); err != nil {
		return false, backupError{err}
	}
	// 改名替换前再读一次原文件: 这期间被微信改写过的, 留到下次检查。
	unchanged := func() error {
		now, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(now, orig) {
			return unexpected("the file changed while it was being edited")
		}
		return nil
	}
	if err := writeAtomic(path, out, info.Mode().Perm(), unchanged); err != nil {
		var skip unexpected
		if errors.As(err, &skip) {
			return false, err
		}
		return false, fmt.Errorf("write: %w", err)
	}
	return true, nil
}

// parse 解析配置, 返回整份文档与其中的 featureSwitch。顶层或 featureSwitch 不是对象时不改。
func parse(body []byte) (doc, sw map[string]any, err error) {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, nil, unexpected("invalid JSON: " + err.Error())
	}
	doc, ok := v.(map[string]any)
	if !ok {
		return nil, nil, unexpected("the top level is not an object")
	}
	switch s := doc["featureSwitch"].(type) {
	case map[string]any:
		return doc, s, nil
	case nil:
		return nil, nil, unexpected("no featureSwitch")
	default:
		return nil, nil, unexpected("featureSwitch is not an object")
	}
}

func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// backupOnce 把原文件存为 dst; dst 已经存在时不覆盖, 留下最早的原件。
func backupOnce(dst string, data []byte) error {
	if _, err := os.Lstat(dst); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	// 也经临时文件写入: 半截的备份一旦留下, 之后就不会再备份。
	return writeAtomic(dst, data, 0o600, nil)
}

// writeAtomic 先写同一目录下的临时文件, 设好权限, 再改名替换 path。check 不为空时在改名前调用,
// 它返回错误就放弃。任何一步失败都删掉临时文件, path 保持原样。
func writeAtomic(path string, data []byte, perm fs.FileMode, check func() error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(name, perm)
	}
	if err == nil && check != nil {
		err = check()
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

// Reason 是给用户看的失败原因: 不带路径, 按界面语言。
func (p Problem) Reason() string {
	var reason string
	switch {
	case inUse(p.Err):
		reason = lang.T("文件正被别的程序占用", "the file is in use by another program")
	case macDenied(p.Err):
		reason = lang.T("系统不允许访问，可能是没有允许本程序访问其他 App 的数据",
			"macOS denied access, possibly because access to data from other apps wasn't allowed")
	case errors.Is(p.Err, fs.ErrPermission):
		reason = lang.T("没有访问权限，或文件正被占用", "access denied, or the file is in use")
	default:
		err := p.Err
		var pe *fs.PathError
		var le *os.LinkError
		if errors.As(err, &pe) {
			err = pe.Err
		} else if errors.As(err, &le) {
			err = le.Err
		}
		reason = strings.TrimRight(err.Error(), ". 。")
	}
	if errors.As(p.Err, new(backupError)) {
		return lang.T("没能备份原文件，", "couldn't back up the original file: ") + reason
	}
	return reason
}

// inUse 判断错误是不是 Windows 上文件被别的程序占用: 共享冲突、锁冲突, 或文件正被映射在内存里。
func inUse(err error) bool {
	var errno syscall.Errno
	if runtime.GOOS != "windows" || !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case 32, 33, 1224: // ERROR_SHARING_VIOLATION、ERROR_LOCK_VIOLATION、ERROR_USER_MAPPED_FILE
		return true
	}
	return false
}

// macDenied 判断错误是不是 macOS 拒绝了访问 (EPERM, operation not permitted)。macOS 14 起访问别的
// 程序的容器目录要经用户允许, 系统的隐私保护拒绝访问时给出的是 EPERM; 普通的文件权限不足是 EACCES,
// 不在此列。
func macDenied(err error) bool {
	return runtime.GOOS == "darwin" && errors.Is(err, syscall.EPERM)
}

// Log 把结果写进日志: 找到配置文件或有没改成的时记一行概况, 再逐个记下改了、没改成和没有动的文件。
// 一个配置文件都没有、也没有没改成的时什么都不记。
func (r Result) Log(logf func(format string, args ...any)) {
	if r.Checked == 0 && len(r.Failed) == 0 {
		return
	}
	logf("【wx_video/liteapp】 checked %d engineConfig.json: changed %d, failed %d, skipped %d",
		r.Checked, len(r.Changed), len(r.Failed), len(r.Skipped))
	for _, c := range r.Changed {
		logf("【wx_video/liteapp】 handleFinder true -> false: %s (backup: %s); restart WeChat to take effect", c.Path, c.Backup)
	}
	for _, p := range r.Failed {
		logf("【wx_video/liteapp】 failed: %s: %v", p.Path, p.Err)
	}
	for _, p := range r.Skipped {
		logf("【wx_video/liteapp】 skipped: %s: %v", p.Path, p.Err)
	}
}
