package winrt

import (
	"context"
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

// writeObject stores o at an address the way COM code does. The address must
// be a plain number until here: the runtime would update a Go pointer to the
// stack when it moves the stack, and hide the mistake this is for.
//
//go:noinline
func writeObject(address uintptr, o *Object) {
	**(***Object)(unsafe.Pointer(&address)) = o
}

// A method can call back into Go (a window procedure does) and grow the
// stack before it writes its result. The result variable must not have been
// on that stack, or the method writes to memory that is no longer ours.
func TestResultsSurviveAMovingStack(t *testing.T) {
	want := fakeObject(t, nil)
	o := fakeObject(t, map[int]any{
		slotQueryInterface: func(_ *Object, _ *windows.GUID, out uintptr) uintptr {
			growStack(256)
			writeObject(out, want)
			return 0
		},
		slotFirst: func(_ *Object, arg, out uintptr) uintptr {
			growStack(256)
			if arg != 7 {
				return 0x80070057 // E_INVALIDARG
			}
			writeObject(out, want)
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

// An operation whose state cannot be read is cancelled: otherwise its prompt
// would stay open with nobody waiting for the answer.
func TestAwaitCancelsWhenTheStateIsUnreadable(t *testing.T) {
	const fail = 0x80004005 // E_FAIL
	for name, status := range map[string]func(*Object, *int32) uintptr{
		"error":          func(*Object, *int32) uintptr { return fail },
		"unknown status": func(_ *Object, s *int32) uintptr { *s = 9; return 0 },
	} {
		cancels := 0
		info := fakeObject(t, map[int]any{
			slotRelease:     func(*Object) uintptr { return 0 },
			slotAsyncStatus: status,
			slotAsyncCancel: func(*Object) uintptr { cancels++; return 0 },
		})
		op := fakeObject(t, map[int]any{
			slotQueryInterface: func(_ *Object, _ *windows.GUID, out **Object) uintptr { *out = info; return 0 },
		})
		if _, err := op.AwaitInt32(context.Background(), func() {}); err == nil {
			t.Errorf("%s: no error", name)
		}
		if cancels != 1 {
			t.Errorf("%s: cancelled %d times, want 1", name, cancels)
		}
	}
}

// Once the context is done, an answer that arrives at the same moment does
// not count.
func TestAwaitIgnoresAnAnswerAfterTheContext(t *testing.T) {
	cancels := 0
	info := fakeObject(t, map[int]any{
		slotRelease:     func(*Object) uintptr { return 0 },
		slotAsyncStatus: func(_ *Object, s *int32) uintptr { *s = asyncCompleted; return 0 },
		slotAsyncCancel: func(*Object) uintptr { cancels++; return 0 },
	})
	op := fakeObject(t, map[int]any{
		slotQueryInterface:  func(_ *Object, _ *windows.GUID, out **Object) uintptr { *out = info; return 0 },
		slotAsyncGetResults: func(_ *Object, r *int32) uintptr { *r = 0; return 0 },
	})
	if r, err := op.AwaitInt32(context.Background(), func() {}); r != 0 || err != nil {
		t.Fatalf("a completed operation gave %d, %v", r, err)
	}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if _, err := op.AwaitInt32(ctx, func() {}); !errors.Is(err, context.Canceled) || cancels != 1 {
		t.Fatalf("after the context: %v, cancelled %d times", err, cancels)
	}
}
