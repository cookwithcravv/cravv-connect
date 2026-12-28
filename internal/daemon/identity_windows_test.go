package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/store"
)

func TestDPAPIRoundTrip(t *testing.T) {
	ctx := context.Background()
	is := DefaultIdentityStore(d2Store(t))
	if _, ok := is.(DPAPIIdentityStore); !ok {
		t.Fatalf("the default store is %T", is)
	}
	if _, found, err := is.Load(ctx); err != nil || found {
		t.Fatalf("empty store: found %v, %v", found, err)
	}
	id, err := LoadOrCreateIdentity(ctx, is)
	if err != nil {
		t.Fatal(err)
	}
	again, err := LoadOrCreateIdentity(ctx, is)
	if err != nil || again.MachineID() != id.MachineID() {
		t.Fatalf("reload: %v", err)
	}
	if err := is.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if _, found, err := is.Load(ctx); err != nil || found {
		t.Fatalf("after Delete: found %v, %v", found, err)
	}
}

func TestDPAPIStoredValueIsNotTheSeed(t *testing.T) {
	ctx := context.Background()
	db := d2Store(t)
	seed := bytes.Repeat([]byte("s"), 32)
	if err := (DPAPIIdentityStore{Settings: db}).Save(ctx, seed); err != nil {
		t.Fatal(err)
	}
	v, _, err := db.GetSetting(ctx, store.SettingIdentitySeed)
	if err != nil {
		t.Fatal(err)
	}
	b64, ok := strings.CutPrefix(v, "dpapi:")
	if !ok {
		t.Fatalf("stored value has no dpapi: prefix")
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, seed) || strings.Contains(v, base64.StdEncoding.EncodeToString(seed)) {
		t.Fatal("the stored value holds the seed")
	}
}

// A value that cannot be read is an error, never a new identity: paired
// machines know this one by its key.
func TestDPAPIRefusesCorruptValue(t *testing.T) {
	ctx := context.Background()
	db := d2Store(t)
	is := DPAPIIdentityStore{Settings: db}
	if err := is.Save(ctx, bytes.Repeat([]byte("s"), 32)); err != nil {
		t.Fatal(err)
	}
	good, _, _ := db.GetSetting(ctx, store.SettingIdentitySeed)
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(good, "dpapi:"))
	raw[len(raw)-1] ^= 1
	for name, bad := range map[string]string{
		"changed":       "dpapi:" + base64.StdEncoding.EncodeToString(raw),
		"cut":           good[:len(good)/2],
		"empty":         "dpapi:",
		"not base64":    "dpapi:***",
		"not encrypted": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("s"), 32)),
	} {
		if err := db.SetSetting(ctx, store.SettingIdentitySeed, bad); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOrCreateIdentity(ctx, is); err == nil {
			t.Errorf("%s: got an identity", name)
		}
		if v, _, _ := db.GetSetting(ctx, store.SettingIdentitySeed); v != bad {
			t.Errorf("%s: the stored value was replaced", name)
		}
	}
}

func TestDiskFree(t *testing.T) {
	n, err := diskFree(t.TempDir())
	if err != nil || n == 0 {
		t.Fatalf("diskFree = %d, %v", n, err)
	}
}
