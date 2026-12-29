package winrt

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// winrt/windows.data.xml.dom.h
var (
	iidXMLDocument   = windows.GUID{Data1: 0xf7f3a506, Data2: 0x1e87, Data3: 0x42d6, Data4: [8]byte{0xbc, 0xfb, 0xb8, 0xc8, 0x09, 0xfa, 0x54, 0x94}}
	iidXMLDocumentIO = windows.GUID{Data1: 0x6cd0e74e, Data2: 0xee65, Data3: 0x4489, Data4: [8]byte{0x9e, 0xbf, 0xca, 0x43, 0xe8, 0x7b, 0xa6, 0x37}}
)

// winrt/windows.ui.notifications.h
var (
	iidToastManager = windows.GUID{Data1: 0x50ac103f, Data2: 0xd235, Data3: 0x4598, Data4: [8]byte{0xbb, 0xef, 0x98, 0xfe, 0x4d, 0x1a, 0x3a, 0xd4}} // IToastNotificationManagerStatics
	iidToastFactory = windows.GUID{Data1: 0x04124b20, Data2: 0x82c6, Data3: 0x4229, Data4: [8]byte{0xb1, 0x09, 0xfd, 0x9e, 0xd4, 0x66, 0x2b, 0x53}} // IToastNotificationFactory
)

const (
	slotLoadXML          = slotFirst     // IXmlDocumentIO
	slotCreateToast      = slotFirst     // IToastNotificationFactory
	slotCreateNotifierID = slotFirst + 1 // IToastNotificationManagerStatics, after CreateToastNotifier
	slotNotifierShow     = slotFirst     // IToastNotifier
	slotNotifierSetting  = slotFirst + 2 // IToastNotifier, after Show and Hide
)

// Toast is a desktop notification. Windows stores its text where every
// program of this user can read it: never put a secret in one.
type Toast struct {
	AppID   string // identifies the app to Windows
	AppName string // shown as the sender
	Title   string
	Text    string
}

// NotificationsOffError is why Windows will not show a notification: a
// NotificationSetting other than Enabled, winrt/windows.ui.notifications.h
// (1 off for this app, 2 off for this user, 3 by group policy, 4 by manifest).
type NotificationsOffError int32

func (e NotificationsOffError) Error() string {
	return fmt.Sprintf("notifications are turned off (NotificationSetting %d)", int32(e))
}

// AppKey is the key under HKEY_CURRENT_USER that registers appID as a sender
// of notifications.
func AppKey(appID string) string { return `Software\Classes\AppUserModelId\` + appID }

// Show registers the app for this user, which a program without an installer
// package needs, and shows the notification. It returns an error when Windows
// says it will not be shown, but no error does not mean a person saw it.
func (t Toast) Show() error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, AppKey(t.AppID), registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("register the notification sender: %w", err)
	}
	err = errors.Join(key.SetStringValue("DisplayName", t.AppName), key.Close())
	if err != nil {
		return fmt.Errorf("register the notification sender: %w", err)
	}
	return Run(MultiThreaded, func() error {
		toast, err := newToast(toastXML(t.Title, t.Text))
		if err != nil {
			return err
		}
		defer toast.Release()
		manager, err := Factory("Windows.UI.Notifications.ToastNotificationManager", &iidToastManager)
		if err != nil {
			return err
		}
		defer manager.Release()
		id, err := NewHString(t.AppID)
		if err != nil {
			return err
		}
		defer id.Delete()
		notifier, err := manager.CallObject(slotCreateNotifierID, uintptr(id))
		if err != nil {
			return fmt.Errorf("create the notifier: %w", err)
		}
		defer notifier.Release()
		// NotificationSetting: 0 is Enabled, the others are the reasons the user
		// or a policy turned it off. The question itself can fail for a sender
		// Windows has not seen before, which says nothing about Show.
		var setting int32
		if err := notifier.Call(slotNotifierSetting, uintptr(unsafe.Pointer(&setting))); err == nil && setting != 0 {
			return NotificationsOffError(setting)
		}
		if err := notifier.Call(slotNotifierShow, uintptr(unsafe.Pointer(toast))); err != nil {
			return fmt.Errorf("show the notification: %w", err)
		}
		return nil
	})
}

// newToast returns a ToastNotification with the given content. Nothing is
// shown yet.
func newToast(content string) (*Object, error) {
	doc, err := activate("Windows.Data.Xml.Dom.XmlDocument")
	if err != nil {
		return nil, err
	}
	defer doc.Release()
	io, err := doc.Query(&iidXMLDocumentIO)
	if err != nil {
		return nil, fmt.Errorf("IXmlDocumentIO: %w", err)
	}
	defer io.Release()
	text, err := NewHString(content)
	if err != nil {
		return nil, err
	}
	defer text.Delete()
	if err := io.Call(slotLoadXML, uintptr(text)); err != nil {
		return nil, fmt.Errorf("load the notification XML: %w", err)
	}
	// CreateToastNotification takes the IXmlDocument interface; activation
	// returned the object as IInspectable.
	xmlDoc, err := doc.Query(&iidXMLDocument)
	if err != nil {
		return nil, fmt.Errorf("IXmlDocument: %w", err)
	}
	defer xmlDoc.Release()
	factory, err := Factory("Windows.UI.Notifications.ToastNotification", &iidToastFactory)
	if err != nil {
		return nil, err
	}
	defer factory.Release()
	toast, err := factory.CallObject(slotCreateToast, uintptr(unsafe.Pointer(xmlDoc)))
	if err != nil {
		return nil, fmt.Errorf("create the notification: %w", err)
	}
	return toast, nil
}
