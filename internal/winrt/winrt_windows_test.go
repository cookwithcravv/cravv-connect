package winrt

import (
	"errors"
	"testing"
	"unsafe"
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
