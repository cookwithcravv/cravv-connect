package winrt

import (
	"errors"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestHStringRefusesNUL(t *testing.T) {
	if h, err := NewHString("safe\x00hidden"); err == nil {
		h.Delete()
		t.Fatal("a text with a NUL was accepted; Windows would show only the part before it")
	}
}

func TestMissingClassAndInterfaceAreErrors(t *testing.T) {
	err := Run(MultiThreaded, func() error {
		if _, err := Factory("Cravv.NoSuchClass", &iidXMLDocument); err == nil {
			t.Error("a class that does not exist gave a factory")
		}
		doc, err := activate("Windows.Data.Xml.Dom.XmlDocument")
		if err != nil {
			return err
		}
		defer doc.Release()
		_, err = doc.Query(&iidToastManager)
		var hr HResult
		if !errors.As(err, &hr) || hr != 0x80004002 { // E_NOINTERFACE
			t.Errorf("Query for an interface it lacks = %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Builds a notification without a notifier, so nothing is registered or
// shown. This runs the same COM calls as Show up to that point.
func TestNewToastTakesAnyText(t *testing.T) {
	err := Run(MultiThreaded, func() error {
		toast, err := newToast(toastXML("a <b> & \"c\"\x00", "</text><actions/>\x07\xff"))
		if err != nil {
			return err
		}
		defer toast.Release()
		// IToastNotification's first method returns the document we gave it.
		doc, err := toast.CallObject(slotFirst)
		if err != nil {
			return err
		}
		doc.Release()
		if bad, err := newToast("<toast>"); err == nil {
			bad.Release()
			t.Error("broken XML was accepted")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestToastManagerFactoryExists(t *testing.T) {
	err := Run(MultiThreaded, func() error {
		m, err := Factory("Windows.UI.Notifications.ToastNotificationManager", &iidToastManager)
		if err != nil {
			return err
		}
		m.Release()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The vtable pointer is the first field of a COM object.
func TestObjectLayout(t *testing.T) {
	if unsafe.Sizeof(Object{}) != unsafe.Sizeof(uintptr(0)) {
		t.Fatal("Object is not one pointer")
	}
	if iidAsyncInfo.String() != "{00000036-0000-0000-C000-000000000046}" {
		t.Fatalf("IAsyncInfo = %s", iidAsyncInfo)
	}
}

// growStack uses far more stack than a new goroutine has, so the runtime
// moves the stack, and everything on it, to other memory.
//
//go:noinline
func growStack(depth int) byte {
	var frame [1024]byte
	frame[depth%len(frame)] = byte(depth)
	if depth == 0 {
		return frame[0]
	}
	return growStack(depth-1) + frame[depth%len(frame)]
}

// fakeObject is a COM object with Go functions as methods.
func fakeObject(t *testing.T, methods map[int]any) *Object {
	t.Helper()
	o := &Object{vtbl: new([32]uintptr)}
	for slot, fn := range methods {
		o.vtbl[slot] = syscall.NewCallback(fn)
	}
	t.Cleanup(func() { runtime.KeepAlive(o) })
	return o
}

// A method can call back into Go (a window procedure does) and grow the
// stack before it writes its result. The result variable must not have been
// on that stack, or the method writes to memory that is no longer ours.
func TestResultsSurviveAMovingStack(t *testing.T) {
	want := fakeObject(t, nil)
	o := fakeObject(t, map[int]any{
		slotQueryInterface: func(_ *Object, _ *windows.GUID, out **Object) uintptr {
			growStack(256)
			*out = want
			return 0
		},
		slotFirst: func(_ *Object, arg uintptr, out **Object) uintptr {
			growStack(256)
			if arg != 7 {
				return 0x80070057 // E_INVALIDARG
			}
			*out = want
			return 0
		},
	})
	calls := map[string]func() (*Object, error){
		"Query":      func() (*Object, error) { return o.Query(&iidAsyncInfo) },
		"CallObject": func() (*Object, error) { return o.CallObject(slotFirst, 7) },
	}
	for name, call := range calls {
		var got *Object
		var err error
		done := make(chan struct{})
		go func() { // a new goroutine starts with a small stack
			defer close(done)
			got, err = call()
		}()
		<-done
		if err != nil || got != want {
			t.Errorf("%s = %p, %v; want %p", name, got, err, want)
		}
	}
}
