package hello

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/winrt"
)

const verifierClass = "Windows.Security.Credentials.UI.UserConsentVerifier"

// Sources, all in Windows SDK 10.0.26100.0 (see internal/winrt):
var (
	// IUserConsentVerifierStatics, winrt/windows.security.credentials.ui.h.
	iidVerifierStatics = windows.GUID{Data1: 0xaf4f3f91, Data2: 0x564c, Data3: 0x4ddc, Data4: [8]byte{0xb8, 0xb5, 0x97, 0x34, 0x47, 0x62, 0x7c, 0x65}}
	// IAsyncOperation<UserConsentVerificationResult>, same header.
	iidAsyncVerification = windows.GUID{Data1: 0xfd596ffd, Data2: 0x2318, Data3: 0x558f, Data4: [8]byte{0x9d, 0xbe, 0xd2, 0x1d, 0xf4, 0x37, 0x64, 0xa5}}
	// IUserConsentVerifierInterop, um/UserConsentVerifierInterop.idl. It
	// derives from IInspectable, not from IUnknown.
	iidVerifierInterop = windows.GUID{Data1: 0x39e050c3, Data2: 0x4e74, Data3: 0x441a, Data4: [8]byte{0x8d, 0xc0, 0xb8, 0x11, 0x04, 0xdf, 0x94, 0x9c}}
)

// Each is the first method of its interface, after the 6 of IInspectable.
const (
	slotCheckAvailability         = 6 // IUserConsentVerifierStatics
	slotRequestVerificationWindow = 6 // IUserConsentVerifierInterop
)

// availableNow is UserConsentVerifierAvailability_Available.
const availableNow = 0

// availabilityTimeout bounds the availability check, which needs no person.
const availabilityTimeout = 10 * time.Second

// New returns the Windows Hello Asker.
func New() Asker { return windowsHello{check: checkAvailability} }

type windowsHello struct{ check func() (int32, error) }

func (h windowsHello) Available() bool {
	state, err := h.check()
	return err == nil && state == availableNow
}

// checkAvailability returns the UserConsentVerifierAvailability. It fails
// when this Windows cannot show the prompt for a desktop window at all.
func checkAvailability() (state int32, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), availabilityTimeout)
	defer cancel()
	err = winrt.Run(winrt.MultiThreaded, func() error {
		interop, err := winrt.Factory(verifierClass, &iidVerifierInterop)
		if err != nil {
			return err
		}
		interop.Release()
		statics, err := winrt.Factory(verifierClass, &iidVerifierStatics)
		if err != nil {
			return err
		}
		defer statics.Release()
		op, err := statics.CallObject(slotCheckAvailability)
		if err != nil {
			return fmt.Errorf("CheckAvailabilityAsync: %w", err)
		}
		defer op.Release()
		state, err = op.AwaitInt32(ctx, func() { time.Sleep(20 * time.Millisecond) })
		return err
	})
	return state, err
}

// Ask shows the prompt on top of a small window of ours, on a thread of its
// own that runs the message loop both need.
func (windowsHello) Ask(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrCancelled, err)
	}
	return winrt.Run(winrt.SingleThreaded, func() error { return ask(ctx, text) })
}

func ask(ctx context.Context, text string) error {
	// Microsoft documents this interface for Windows 11 only. Without it the
	// other call, RequestVerificationAsync, would show a prompt that no
	// window owns and that can stay hidden behind others, so there is none.
	interop, err := winrt.Factory(verifierClass, &iidVerifierInterop)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer interop.Release()
	message, err := winrt.NewHString(text)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer message.Delete()
	hwnd, err := openWindow()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer procDestroyWindow.Call(hwnd)

	op, err := interop.CallObject(slotRequestVerificationWindow, hwnd, uintptr(message), uintptr(unsafe.Pointer(&iidAsyncVerification)))
	if err != nil {
		return fmt.Errorf("%w: RequestVerificationForWindowAsync: %w", ErrUnavailable, err)
	}
	defer op.Release()
	result, err := op.AwaitInt32(ctx, pumpMessages)
	switch {
	case err == nil:
		return resultError(result)
	case ctx.Err() != nil || errors.Is(err, winrt.ErrAsyncCanceled):
		return fmt.Errorf("%w: %w", ErrCancelled, err)
	default:
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
}

var (
	user32                   = windows.NewLazySystemDLL("user32.dll")
	procCreateWindowEx       = user32.NewProc("CreateWindowExW")
	procDestroyWindow        = user32.NewProc("DestroyWindow")
	procSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	procGetSystemMetrics     = user32.NewProc("GetSystemMetrics")
	procPeekMessage          = user32.NewProc("PeekMessageW")
	procTranslateMessage     = user32.NewProc("TranslateMessage")
	procDispatchMessage      = user32.NewProc("DispatchMessageW")
	procMsgWaitForMultipleEx = user32.NewProc("MsgWaitForMultipleObjectsEx")
)

// um/WinUser.h
const (
	wsPopup            = 0x80000000
	wsVisible          = 0x10000000
	wsBorder           = 0x00800000
	wsExTopmost        = 0x00000008
	ssCenter           = 0x00000001
	ssCenterImage      = 0x00000200 // one line, centred vertically
	smCXScreen         = 0
	smCYScreen         = 1
	pmRemove           = 0x0001
	qsAllInput         = 0x04ff
	mwmoInputAvailable = 0x0004
)

const (
	windowText   = "cravv-connect is asking Windows Hello"
	windowWidth  = 420
	windowHeight = 80
)

// openWindow shows the window that owns the prompt, on top of all others in
// the middle of the main screen. It is a plain system "Static" control, so
// there is no window class or callback of ours. Its button in the taskbar
// leads back to the prompt if that is ever covered.
func openWindow() (uintptr, error) {
	class, err := windows.UTF16PtrFromString("Static")
	if err != nil {
		return 0, err
	}
	title, err := windows.UTF16PtrFromString(windowText)
	if err != nil {
		return 0, err
	}
	w, _, _ := procGetSystemMetrics.Call(smCXScreen)
	h, _, _ := procGetSystemMetrics.Call(smCYScreen)
	x := max(0, (int32(w)-windowWidth)/2)
	y := max(0, (int32(h)-windowHeight)/2)
	hwnd, _, callErr := procCreateWindowEx.Call(
		wsExTopmost,
		uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)),
		wsPopup|wsVisible|wsBorder|ssCenter|ssCenterImage,
		uintptr(x), uintptr(y), windowWidth, windowHeight,
		0, 0, 0, 0)
	runtime.KeepAlive(class)
	runtime.KeepAlive(title)
	if hwnd == 0 {
		return 0, fmt.Errorf("CreateWindowEx: %w", callErr)
	}
	// Windows may refuse this for a background process. The window is still on
	// top, and Windows brings up its own prompt.
	procSetForegroundWindow.Call(hwnd)
	return hwnd, nil
}

// msg is MSG, um/WinUser.h.
type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	x, y    int32
}

// pumpMessages handles the window messages waiting for this thread, then
// waits up to 50 ms for more.
func pumpMessages() {
	var m msg
	for {
		got, _, _ := procPeekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, pmRemove)
		if int32(got) == 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
	procMsgWaitForMultipleEx.Call(0, 0, 50, qsAllInput, mwmoInputAvailable)
}
