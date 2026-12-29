package auth

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/core"
)

// LogonUserW arguments, um/WinBase.h (Windows SDK 10.0.26100.0).
const (
	logon32LogonInteractive = 2
	logon32ProviderDefault  = 0
)

var procLogonUser = windows.NewLazySystemDLL("advapi32.dll").NewProc("LogonUserW")

// logonVerifier checks a password by logging on with it, and accepts it only
// when the account that logged on is the one this process runs as.
type logonVerifier struct {
	logon func(user, domain, password *uint16) (windows.Token, error)
}

// NewPAM returns the Windows password check. Windows has no PAM: the only
// allowed service is "windows", and any other yields a Verifier that never
// tries a logon and fails every check with an error matching
// ErrServiceNotAllowed and ErrUnavailable.
func NewPAM(service string) Verifier {
	if err := CheckPAMService(service); err != nil {
		return refused{err: err}
	}
	return logonVerifier{logon: logonUser}
}

// SelfTestExempt: see the interface.
func (logonVerifier) SelfTestExempt() {}

// Verify logs on as username. Windows counts a wrong password toward the
// account's lockout policy, so it never makes a logon that cannot succeed.
func (v logonVerifier) Verify(username, password string) error {
	if password == "" {
		return ErrEmptyPassword
	}
	user, domain := splitAccount(username)
	userPtr, err := windows.UTF16PtrFromString(user)
	if err != nil {
		return fmt.Errorf("auth: user name: %w", err)
	}
	var domainPtr *uint16
	if domain != "" {
		if domainPtr, err = windows.UTF16PtrFromString(domain); err != nil {
			return fmt.Errorf("auth: domain name: %w", err)
		}
	}
	pw, err := windows.UTF16FromString(password)
	if err != nil {
		// It holds a NUL, which no password can. Windows would check only the
		// part before it.
		return core.ErrBadPassword
	}
	defer clear(pw)

	token, err := v.logon(userPtr, domainPtr, &pw[0])
	if err != nil {
		return logonError(err)
	}
	defer token.Close()
	// With the Guest account on, Windows can log an unknown user on as Guest.
	same, err := sameUserAsProcess(token)
	if err != nil {
		return fmt.Errorf("auth: compare accounts: %w", err)
	}
	if !same {
		return core.ErrBadPassword
	}
	return nil
}

// splitAccount splits DOMAIN\user. A name with an @ carries its domain, and
// LogonUserW wants none; any other plain name is looked up on this PC only.
func splitAccount(username string) (user, domain string) {
	if d, u, ok := strings.Cut(username, `\`); ok {
		return u, d
	}
	if strings.Contains(username, "@") {
		return username, ""
	}
	return username, "."
}

func logonUser(user, domain, password *uint16) (windows.Token, error) {
	var token windows.Token
	ok, _, err := procLogonUser.Call(
		uintptr(unsafe.Pointer(user)), uintptr(unsafe.Pointer(domain)), uintptr(unsafe.Pointer(password)),
		logon32LogonInteractive, logon32ProviderDefault, uintptr(unsafe.Pointer(&token)))
	if int32(ok) == 0 {
		return 0, err
	}
	return token, nil
}

// logonError maps the reasons LogonUserW gives. An unknown user is a wrong
// password too: Windows does not say which it was.
func logonError(err error) error {
	switch {
	case errors.Is(err, windows.ERROR_LOGON_FAILURE):
		return core.ErrBadPassword
	case errors.Is(err, windows.ERROR_ACCOUNT_RESTRICTION),
		errors.Is(err, windows.ERROR_INVALID_LOGON_HOURS),
		errors.Is(err, windows.ERROR_INVALID_WORKSTATION),
		errors.Is(err, windows.ERROR_PASSWORD_EXPIRED),
		errors.Is(err, windows.ERROR_ACCOUNT_DISABLED),
		errors.Is(err, windows.ERROR_ACCOUNT_EXPIRED),
		errors.Is(err, windows.ERROR_PASSWORD_MUST_CHANGE),
		errors.Is(err, windows.ERROR_ACCOUNT_LOCKED_OUT):
		return fmt.Errorf("%w: %w", ErrAccountRejected, err)
	default:
		return fmt.Errorf("auth: logon: %w", err)
	}
}

// sameUserAsProcess reports whether token belongs to the user this process
// runs as.
func sameUserAsProcess(token windows.Token) (bool, error) {
	theirs, err := token.GetTokenUser()
	if err != nil {
		return false, err
	}
	self, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return false, err
	}
	defer self.Close()
	ours, err := self.GetTokenUser()
	if err != nil {
		return false, err
	}
	return theirs.User.Sid.Equals(ours.User.Sid), nil
}
