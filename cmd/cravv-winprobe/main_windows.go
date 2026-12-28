// Command cravv-winprobe is a throwaway program that a teammate runs on
// their own PC to answer questions no build runner can: does Windows Hello
// show up in front when a background process asks, does Windows accept the
// account's password from us, do notifications appear, and does the Hello
// prompt show a long text in full.
//
// It writes no file, uses no network, and never prints the password or the
// user name: everything in the block to copy back goes through describe,
// passwordResult or a fixed text.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/term"

	"github.com/cookwithcravv/cravv-connect/internal/auth"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/winrt"
)

const (
	helloChildArg = "hello-child" // how the probe starts its background copy
	promptDelay   = 5 * time.Second
	promptTimeout = 2 * time.Minute
	notAsked      = "not asked"

	// The notification check uses the real app ID, since that is what has to
	// work, and removes its registration afterwards.
	toastAppID = "Cravv.Connect"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == helloChildArg {
		helloChild(os.Args[2])
		return
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		fmt.Fprintln(os.Stderr, "Please start cravv-winprobe with a double click, or from PowerShell or the Command Prompt.")
		os.Exit(1)
	}
	fmt.Print(`cravv-winprobe: three short checks for cravv-connect on Windows, and
one optional one.

It writes no file and sends nothing anywhere. It never shows your password or
your user name. At the end it prints a short result for you to copy back.
Nothing happens until you press Enter. Press Ctrl+C to stop at any time.
`)
	r := results{windows: windowsVersion(), arch: architecture(), account: accountType()}
	checkHello(&r)
	checkPassword(&r)
	checkNotification(&r)
	checkLongPrompts(&r)
	fmt.Print("\nDone. Please copy everything between the two lines and send it back.\n\n", r.block(), "\nPress Enter to close.")
	readLine()
}

// results are the lines of the block to copy back.
type results struct {
	windows, arch, account string
	hello, front, face     string
	before                 string // who had the foreground before the prompt
	password               string
	toast, toastSeen       string
	long                   []string // one line per long prompt; none when skipped
}

func (r results) block() string {
	long := " skipped"
	if len(r.long) > 0 {
		long = "\n   " + strings.Join(r.long, "\n   ")
	}
	return strings.Join([]string{
		"---------- cravv-winprobe ----------",
		"Windows: " + r.windows,
		"Architecture: " + r.arch,
		"Account type: " + r.account,
		"1. Windows Hello: " + r.hello,
		"   In front just before the prompt: " + r.before,
		"   Did the prompt appear in front? " + r.front,
		"   Did your face approve it before you clicked anything? " + r.face,
		"2. Windows password: " + r.password,
		"3. Notification: " + r.toast,
		"   Did a notification appear? " + r.toastSeen,
		"4. Long prompts:" + long,
		"------------------------------------",
		"",
	}, "\n")
}

func checkHello(r *results) {
	r.before, r.front, r.face = "unknown", notAsked, notAsked
	fmt.Print(`
Check 1 of 4: Windows Hello (face, fingerprint or PIN)
After you press Enter, click into another window right away, for example your
browser, and stay there. After 5 seconds a Windows Hello prompt should appear.
Approve it, then come back here. If no prompt appears, wait 2 minutes.
Press Enter to start.`)
	if !readLine() {
		r.hello = "stopped"
		return
	}
	fmt.Println("Click into another window now...")
	r.before, r.hello = askInBackground()
	fmt.Println("Result:", r.hello)
	if strings.HasPrefix(r.hello, unavailablePrefix) {
		return // there was no prompt to ask about
	}
	r.front = choose("Did the prompt appear in front of the other window? (y = yes, n = no): ",
		map[string]string{"y": "yes", "n": "no"})
	r.face = choose("Did your face approve it before you clicked anything? (y = yes, n = no, x = I did not use my face): ",
		map[string]string{"y": "yes", "n": "no", "x": "did not use face"})
}

// askInBackground shows the prompt the way the daemon would: from a process
// with no console and no window that the person was working in. It returns
// who had the foreground just before, and the result.
func askInBackground() (before, result string) {
	exe, err := os.Executable()
	if err != nil {
		return "unknown", "could not start the background copy (" + describe(err) + ")"
	}
	ctx, cancel := context.WithTimeout(context.Background(), promptDelay+promptTimeout+30*time.Second)
	defer cancel()
	// The person just pressed Enter here, so the foreground window is the one
	// the probe runs in.
	cmd := exec.CommandContext(ctx, exe, helloChildArg, windowID(windows.GetForegroundWindow()))
	// No HideWindow: it could also make Windows hide the first window the
	// copy shows, which is the one that owns the prompt.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	out, err := cmd.Output()
	if err != nil {
		return "unknown", "the background copy failed (" + describe(err) + ")"
	}
	before, result, _ = strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(before), result
}

// windowID identifies a window to the background copy.
func windowID(w windows.HWND) string { return strconv.FormatUint(uint64(w), 10) }

const unavailablePrefix = "not available"

// helloChild is the background copy. It prints two lines to the pipe that
// askInBackground reads: who had the foreground, and the result.
func helloChild(probeWindow string) {
	time.Sleep(promptDelay)
	ctx, cancel := context.WithTimeout(context.Background(), promptTimeout)
	defer cancel()
	fmt.Println(foreground(probeWindow))
	start := time.Now()
	err := hello.New().Ask(ctx, "Test from cravv-winprobe. Approve this to finish check 1.")
	fmt.Println(helloResult(err, time.Since(start)))
}

// foreground says who owns the window the person is working in. "The prompt
// appeared in front" only proves something if that was another program. The
// answer is one of a few fixed texts, never a window title.
func foreground(probeWindow string) string {
	w := windows.GetForegroundWindow()
	if w == 0 {
		return "no window"
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(w, &pid); err != nil {
		return "unknown"
	}
	return foregroundOwner(pid == windows.GetCurrentProcessId(), windowID(w) == probeWindow)
}

func foregroundOwner(self, probe bool) string {
	switch {
	case self:
		return "the background copy itself"
	case probe:
		return "the probe's own window"
	default:
		return "another program"
	}
}

func helloResult(err error, took time.Duration) string {
	after := fmt.Sprintf(" after %.1f seconds", took.Seconds())
	switch {
	case err == nil:
		return "approved" + after
	case errors.Is(err, context.DeadlineExceeded):
		return "no answer" + after
	case errors.Is(err, hello.ErrUnavailable):
		// Our own words, with an error code at most.
		return unavailablePrefix + " (" + err.Error() + ")"
	case errors.Is(err, hello.ErrBusy):
		return "busy" + after
	case errors.Is(err, hello.ErrCancelled):
		return "not approved" + after + " (" + err.Error() + ")"
	default:
		return "failed (" + describe(err) + ")"
	}
}

func checkPassword(r *results) {
	r.password = "skipped"
	fmt.Print(`
Check 2 of 4: your Windows password
This checks if Windows accepts your password from this program. Type the
password of your Windows account, NOT your PIN. Nothing shows while you type.
There is only one try, and a wrong password counts as one failed sign-in. If
you are not sure of it, type nothing and press Enter to skip this check.
Press Enter to start.`)
	if !readLine() {
		return
	}
	// Keys pressed too early must not become part of a password.
	_ = windows.FlushConsoleInputBuffer(windows.Handle(os.Stdin.Fd()))
	fmt.Print("Windows password: ")
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		r.password = "could not read it (" + describe(err) + ")"
		return
	}
	if len(password) == 0 {
		fmt.Println("Skipped.")
		return
	}
	defer clear(password)
	name, err := auth.CurrentUsername()
	if err != nil {
		r.password = "could not find the account (" + describe(err) + ")"
		return
	}
	r.password = passwordResult(auth.DefaultVerifier().Verify(name, string(password)))
	fmt.Println("Result:", r.password)
}

func passwordResult(err error) string {
	switch {
	case err == nil:
		return "accepted"
	case errors.Is(err, core.ErrBadPassword):
		return "refused as wrong"
	case errors.Is(err, auth.ErrAccountRejected):
		return "account not allowed to sign in (" + describe(err) + ")"
	default:
		return "could not be checked (" + describe(err) + ")"
	}
}

func checkNotification(r *results) {
	r.toast, r.toastSeen = "skipped", notAsked
	fmt.Print(`
Check 3 of 4: a notification
Press Enter, then look at the corner of the screen where notifications appear.`)
	if !readLine() {
		return
	}
	existing, err := registry.OpenKey(registry.CURRENT_USER, winrt.AppKey(toastAppID), registry.QUERY_VALUE)
	if err == nil {
		existing.Close() // cravv-connect is installed here: leave its key alone
	} else {
		defer registry.DeleteKey(registry.CURRENT_USER, winrt.AppKey(toastAppID))
	}
	err = winrt.Toast{
		AppID: toastAppID, AppName: "cravv-connect",
		Title: "cravv-connect", Text: "This is the test notification from cravv-winprobe.",
	}.Show()
	if err != nil {
		r.toast = "failed (" + describe(err) + ")"
		fmt.Println("Result:", r.toast)
		return
	}
	r.toast = "sent"
	r.toastSeen = choose("Did a notification appear? (y = yes, n = no, l = only in the notification list): ",
		map[string]string{"y": "yes", "n": "no", "l": "only in the notification list"})
}

// describe says what failed without quoting the error. Some errors hold a
// path (C:\Users\<name>\...), and with it the user name.
func describe(err error) string {
	var hr winrt.HResult
	var off winrt.NotificationsOffError
	var errno syscall.Errno
	var exit *exec.ExitError
	switch {
	case errors.As(err, &hr):
		return hr.Error()
	case errors.As(err, &off):
		return off.Error()
	case errors.As(err, &errno):
		return fmt.Sprintf("Windows error %d", uint32(errno))
	case errors.As(err, &exit):
		return fmt.Sprintf("exit code %d", exit.ExitCode())
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	default:
		return "unknown error"
	}
}

// readLine waits for Enter; false means the input ended.
func readLine() bool {
	_, ok := line()
	return ok
}

// line reads one byte at a time: a buffer could swallow the start of what is
// typed at the password question.
func line() (string, bool) {
	var b strings.Builder
	var c [1]byte
	for {
		n, err := os.Stdin.Read(c[:])
		if n == 1 {
			if c[0] == '\n' {
				return strings.TrimSpace(b.String()), true
			}
			b.WriteByte(c[0])
			continue
		}
		if err != nil && !errors.Is(err, io.ErrNoProgress) {
			return "", false
		}
	}
}

// choose repeats a question until one of the given letters is typed, so no
// free text ends up in the result.
func choose(question string, answers map[string]string) string {
	for {
		fmt.Print(question)
		s, ok := line()
		if !ok {
			return "no answer"
		}
		if a, ok := answers[strings.ToLower(s)]; ok {
			return a
		}
	}
}

// verNTWorkstation is VER_NT_WORKSTATION, um/winnt.h.
const verNTWorkstation = 1

func windowsVersion() string {
	v := windows.RtlGetVersion()
	name := "Windows 10"
	switch {
	case v.ProductType != verNTWorkstation:
		name = "Windows Server"
	case v.BuildNumber >= 22000:
		name = "Windows 11"
	}
	return fmt.Sprintf("%s (%d.%d.%d)", name, v.MajorVersion, v.MinorVersion, v.BuildNumber)
}

// IMAGE_FILE_MACHINE_*, um/winnt.h
var machines = map[uint16]string{0x8664: "amd64", 0xaa64: "arm64"}

// architecture names the PC's processor, and says so when Windows only
// emulates this program's.
func architecture() string {
	var process, native uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &process, &native); err != nil {
		return runtime.GOARCH + " program, processor unknown (" + describe(err) + ")"
	}
	name, ok := machines[native]
	if !ok {
		name = fmt.Sprintf("machine 0x%04x", native)
	}
	if name != runtime.GOARCH {
		name += " (running the " + runtime.GOARCH + " program)"
	}
	return name
}

// accountType is local, Microsoft, domain or Entra, without the name.
func accountType() string {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return "unknown (" + describe(err) + ")"
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "unknown (" + describe(err) + ")"
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		return "unknown (" + describe(err) + ")"
	}
	local := false
	for _, g := range groups.AllGroups() {
		// SECURITY_LOCAL_ACCOUNT_RID, um/winnt.h: every local account has it,
		// one linked to a Microsoft account too.
		local = local || g.Sid.String() == "S-1-5-113"
	}
	if !local {
		return accountKind(user.User.Sid.String(), false, false)
	}
	linked, err := linkedToMicrosoft()
	if err != nil {
		return "local or Microsoft (" + describe(err) + ")"
	}
	return accountKind(user.User.Sid.String(), true, linked)
}

func accountKind(sid string, local, linked bool) string {
	switch {
	case strings.HasPrefix(sid, "S-1-12-1-"):
		return "Entra"
	case local && linked:
		return "Microsoft"
	case local:
		return "local"
	case strings.HasPrefix(sid, "S-1-5-21-"):
		return "domain"
	default:
		return "other"
	}
}

// userInfo24 is USER_INFO_24, um/LMaccess.h. We read only the first field:
// the others name the person.
type userInfo24 struct {
	internetIdentity int32
	flags            uint32
	providerName     *uint16
	principalName    *uint16
	userSid          *windows.SID
}

// linkedToMicrosoft reports whether the current local account signs in with
// a Microsoft account.
func linkedToMicrosoft() (bool, error) {
	name, err := auth.CurrentUsername()
	if err != nil {
		return false, err
	}
	if _, user, ok := strings.Cut(name, `\`); ok {
		name = user
	}
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false, err
	}
	var buf *byte
	if err := windows.NetUserGetInfo(nil, p, 24, &buf); err != nil {
		return false, err
	}
	defer windows.NetApiBufferFree(buf)
	return (*userInfo24)(unsafe.Pointer(buf)).internetIdentity != 0, nil
}
