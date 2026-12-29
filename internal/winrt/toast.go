// Package winrt calls the few Windows Runtime APIs cravv-connect needs
// (Windows Hello and notifications) without cgo.
package winrt

import (
	"encoding/xml"
	"strings"
)

// toastXML is the content of a notification with a title and one text.
// EscapeText also replaces characters XML does not allow, so any text gives
// a document Windows accepts, and none can add elements to it.
func toastXML(title, text string) string {
	var b strings.Builder
	b.WriteString(`<toast><visual><binding template="ToastGeneric"><text>`)
	_ = xml.EscapeText(&b, []byte(title)) // a strings.Builder never fails
	b.WriteString(`</text><text>`)
	_ = xml.EscapeText(&b, []byte(text))
	b.WriteString(`</text></binding></visual></toast>`)
	return b.String()
}
