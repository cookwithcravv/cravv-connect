package winrt

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The interface IDs and vtable slots in this package and in internal/hello
// come from the headers of Windows SDK 10.0.26100.0 (NuGet package
// Microsoft.Windows.SDK.CPP 10.0.26100.9457, c/Include/10.0.26100.0), and
// agree with the bindings generated from the Windows metadata in
// github.com/microsoft/windows-rs at commit 6876fedabae5. Each one names its
// header. A slot counts the methods before it: IUnknown has 3
// (QueryInterface, AddRef, Release) and IInspectable adds 3, so the first
// method of a WinRT interface is slot 6.
const (
	slotQueryInterface = 0
	slotRelease        = 2
	slotFirst          = 6 // first method after IInspectable
)

// IAsyncInfo, winrt/asyncinfo.h.
var iidAsyncInfo = windows.GUID{Data1: 0x00000036, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}

const (
	slotAsyncStatus    = slotFirst + 1 // after get_Id
	slotAsyncErrorCode = slotFirst + 2
	slotAsyncCancel    = slotFirst + 3

	// IAsyncOperation<T>, IAsyncOperation_impl in
	// winrt/windows.foundation.collections.h: after put_Completed and
	// get_Completed.
	slotAsyncGetResults = slotFirst + 2
)

// AsyncStatus, winrt/asyncinfo.h.
const (
	asyncStarted   = 0
	asyncCompleted = 1
	asyncCanceled  = 2
	asyncError     = 3
)

// ErrAsyncCanceled is returned by AwaitInt32 when the operation was cancelled
// by something other than our context.
var ErrAsyncCanceled = errors.New("the operation was cancelled")

// cancelGrace is how long AwaitInt32 keeps running a cancelled operation so
// that Windows can take its prompt down.
const cancelGrace = 2 * time.Second

// Apartment is the COM apartment type of a thread (RO_INIT_TYPE, roapi.h).
type Apartment uintptr

const (
	SingleThreaded Apartment = 0 // for a thread with windows and a message loop
	MultiThreaded  Apartment = 1
)

// combase.dll is present on every Windows version we support.
var (
	combase                    = windows.NewLazySystemDLL("combase.dll")
	procRoInitialize           = combase.NewProc("RoInitialize")
	procRoUninitialize         = combase.NewProc("RoUninitialize")
	procRoGetActivationFactory = combase.NewProc("RoGetActivationFactory")
	procRoActivateInstance     = combase.NewProc("RoActivateInstance")
	procWindowsCreateString    = combase.NewProc("WindowsCreateString")
	procWindowsDeleteString    = combase.NewProc("WindowsDeleteString")
)

// HResult is a failed HRESULT.
type HResult uint32

func (h HResult) Error() string { return fmt.Sprintf("HRESULT 0x%08X", uint32(h)) }

// check turns the return value of a call into an error. An HRESULT is 32
// bits: the upper half of the register is undefined.
func check(r uintptr) error {
	if int32(r) < 0 {
		return HResult(uint32(r))
	}
	return nil
}

// Run calls fn on its own OS thread, in the given apartment, and waits for
// it. COM objects belong to the thread's apartment: fn must release every one
// it gets and must not hand them to another goroutine.
func Run(apartment Apartment, fn func() error) error {
	done := make(chan error, 1)
	go func() {
		// Never unlocked: the thread ends with this goroutine, so nothing left
		// on it (its message queue, or the apartment another library may have
		// chosen) reaches other Go code.
		runtime.LockOSThread()
		done <- func() error {
			// S_FALSE (already initialised) must be balanced too.
			r, _, _ := procRoInitialize.Call(uintptr(apartment))
			if err := check(r); err != nil {
				return fmt.Errorf("RoInitialize: %w", err)
			}
			defer procRoUninitialize.Call()
			return fn()
		}()
	}()
	return <-done
}

// HString is a Windows Runtime string. The zero value is the empty string.
type HString uintptr

// NewHString copies s; the caller must Delete it. Text with a NUL character
// is refused, since Windows would show only what comes before it.
func NewHString(s string) (HString, error) {
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return 0, fmt.Errorf("text with a NUL character: %w", err)
	}
	var h HString
	r, _, _ := procWindowsCreateString.Call(uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&h)))
	if err := check(r); err != nil {
		return 0, fmt.Errorf("WindowsCreateString: %w", err)
	}
	return h, nil
}

// Delete frees the string.
func (h HString) Delete() { procWindowsDeleteString.Call(uintptr(h)) }

// Object is a COM object. It lives outside the Go heap; Release it once.
type Object struct{ vtbl *[32]uintptr }

// Call calls the method in the given vtable slot. The directive keeps
// pointers that callers pass as uintptr(unsafe.Pointer(&x)) valid until the
// call returns, as for windows.Proc.Call. It only sees conversions written
// directly in the argument list: one hidden in an append or a variable leaves
// x on the stack, which can move during the call.
//
//go:uintptrescapes
func (o *Object) Call(slot int, args ...uintptr) error {
	all := append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)
	r, _, _ := syscall.SyscallN(o.vtbl[slot], all...)
	return check(r)
}

// Release drops our reference. The object must not be used afterwards.
func (o *Object) Release() {
	// Release returns the remaining count, not an HRESULT.
	syscall.SyscallN(o.vtbl[slotRelease], uintptr(unsafe.Pointer(o)))
}

// Query returns another interface of the same object, with its own reference.
func (o *Object) Query(iid *windows.GUID) (*Object, error) {
	var out *Object
	err := o.Call(slotQueryInterface, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	return got(out, err)
}

// got refuses a success without an object, so callers never see nil, nil.
func got(o *Object, err error) (*Object, error) {
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, errors.New("Windows returned no object")
	}
	return o, nil
}

// CallObject calls a method whose last parameter returns an object.
//
//go:uintptrescapes
func (o *Object) CallObject(slot int, args ...uintptr) (*Object, error) {
	var out *Object
	err := o.callOut(slot, uintptr(unsafe.Pointer(&out)), args...)
	return got(out, err)
}

// callOut is Call with out as the method's last parameter. It exists so that
// CallObject can convert its pointer directly in the argument list (see Call).
//
//go:uintptrescapes
func (o *Object) callOut(slot int, out uintptr, args ...uintptr) error {
	return o.Call(slot, append(args[:len(args):len(args)], out)...)
}

// Factory returns an interface of a runtime class's activation factory,
// where its static methods are.
func Factory(class string, iid *windows.GUID) (*Object, error) {
	name, err := NewHString(class)
	if err != nil {
		return nil, err
	}
	defer name.Delete()
	var out *Object
	r, _, _ := procRoGetActivationFactory.Call(uintptr(name), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if out, err = got(out, check(r)); err != nil {
		return nil, fmt.Errorf("%s: %w", class, err)
	}
	return out, nil
}

// activate creates an instance of a runtime class with no parameters.
func activate(class string) (*Object, error) {
	name, err := NewHString(class)
	if err != nil {
		return nil, err
	}
	defer name.Delete()
	var out *Object
	r, _, _ := procRoActivateInstance.Call(uintptr(name), uintptr(unsafe.Pointer(&out)))
	if out, err = got(out, check(r)); err != nil {
		return nil, fmt.Errorf("%s: %w", class, err)
	}
	return out, nil
}

// AwaitInt32 waits for o, an IAsyncOperation of an enum, and returns its
// result. It polls, which needs no callback object, and calls idle between
// polls; idle must return within a fraction of a second, and must run the
// message loop on a thread that has windows.
//
// Once ctx is done the operation is cancelled and the result is always ctx's
// error, even if an answer arrives at the same moment. It is also cancelled
// when its state cannot be read, so that no prompt stays open. Without
// IAsyncInfo there is nothing to cancel it with; the caller then closes the
// window that owns the prompt, which may or may not take the prompt down (not
// tested on a real PC).
func (o *Object) AwaitInt32(ctx context.Context, idle func()) (int32, error) {
	info, err := o.Query(&iidAsyncInfo)
	if err != nil {
		return 0, fmt.Errorf("IAsyncInfo: %w", err)
	}
	defer info.Release()
	status := func() (int32, error) {
		s := int32(-1)
		err := info.Call(slotAsyncStatus, uintptr(unsafe.Pointer(&s)))
		return s, err
	}
	cancel := func() {
		_ = info.Call(slotAsyncCancel)
		for end := time.Now().Add(cancelGrace); time.Now().Before(end); idle() {
			if s, err := status(); err != nil || s != asyncStarted {
				break
			}
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			cancel()
			return 0, err
		}
		s, err := status()
		if err != nil {
			cancel()
			return 0, fmt.Errorf("async status: %w", err)
		}
		switch s {
		case asyncStarted:
			idle()
		case asyncCompleted:
			// Not 0, which means success in the enums we read, in case the
			// call succeeds without writing a result.
			result := int32(-1)
			if err := o.Call(slotAsyncGetResults, uintptr(unsafe.Pointer(&result))); err != nil {
				return 0, fmt.Errorf("async result: %w", err)
			}
			return result, nil
		case asyncCanceled:
			return 0, ErrAsyncCanceled
		case asyncError:
			var code uint32
			if err := info.Call(slotAsyncErrorCode, uintptr(unsafe.Pointer(&code))); err != nil {
				return 0, fmt.Errorf("async error code: %w", err)
			}
			return 0, fmt.Errorf("async operation: %w", HResult(code))
		default:
			cancel()
			return 0, fmt.Errorf("unknown async status %d", s)
		}
	}
}
