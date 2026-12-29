package daemon

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// dpapiPrefix marks a stored seed as encrypted with DPAPI.
const dpapiPrefix = "dpapi:"

// errIdentityUnreadable is returned instead of making a new identity: paired
// machines know this one by its key.
var errIdentityUnreadable = errors.New("the stored identity cannot be read; it belongs to another Windows user or PC, or the store is damaged")

// DPAPIIdentityStore keeps the seed in store.SettingIdentitySeed, encrypted
// by Windows for the current user. That protects a copied disk or backup, not
// against other programs running as this user.
type DPAPIIdentityStore struct{ Settings store.SettingsStore }

// DefaultIdentityStore is the settings store with DPAPI encryption.
func DefaultIdentityStore(settings store.SettingsStore) IdentityStore {
	return DPAPIIdentityStore{Settings: settings}
}

// Load returns the stored seed, if any. A value that is not encrypted, or not
// for this user, is an error.
func (s DPAPIIdentityStore) Load(ctx context.Context) ([]byte, bool, error) {
	v, ok, err := s.Settings.GetSetting(ctx, store.SettingIdentitySeed)
	if err != nil || !ok || v == "" {
		return nil, false, err
	}
	b64, ok := strings.CutPrefix(v, dpapiPrefix)
	if !ok {
		return nil, false, errIdentityUnreadable
	}
	enc, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, false, fmt.Errorf("%w (%w)", errIdentityUnreadable, err)
	}
	seed, err := dpapiDecrypt(enc)
	if err != nil {
		return nil, false, fmt.Errorf("%w (%w)", errIdentityUnreadable, err)
	}
	return seed, true, nil
}

// Save stores the seed.
func (s DPAPIIdentityStore) Save(ctx context.Context, seed []byte) error {
	enc, err := dpapiEncrypt(seed)
	if err != nil {
		return fmt.Errorf("encrypt the identity: %w", err)
	}
	return s.Settings.SetSetting(ctx, store.SettingIdentitySeed, dpapiPrefix+base64.StdEncoding.EncodeToString(enc))
}

// Delete clears the seed.
func (s DPAPIIdentityStore) Delete(ctx context.Context) error {
	return s.Settings.SetSetting(ctx, store.SettingIdentitySeed, "")
}

// The daemon has nobody to ask, so Windows must never show a dialog.
func dpapiEncrypt(b []byte) ([]byte, error) {
	return dpapi(b, func(in, out *windows.DataBlob) error {
		return windows.CryptProtectData(in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, out)
	})
}

func dpapiDecrypt(b []byte) ([]byte, error) {
	return dpapi(b, func(in, out *windows.DataBlob) error {
		return windows.CryptUnprotectData(in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, out)
	})
}

// dpapi runs call on b and copies out the buffer Windows allocated.
func dpapi(b []byte, call func(in, out *windows.DataBlob) error) ([]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("no data")
	}
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var out windows.DataBlob
	if err := call(&in, &out); err != nil {
		return nil, err
	}
	if out.Data == nil {
		return nil, errors.New("no data returned")
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	buf := unsafe.Slice(out.Data, out.Size)
	defer clear(buf) // the seed, when decrypting
	return append([]byte(nil), buf...), nil
}
