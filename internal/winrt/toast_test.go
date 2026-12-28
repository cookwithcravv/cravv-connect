package winrt

import (
	"encoding/xml"
	"testing"
)

// Text from elsewhere cannot add elements (buttons, links, images) to the
// notification: it always comes back as the text it was.
func TestToastXMLEscapesText(t *testing.T) {
	const title, text = `a <b> & "c"`, `</text><text>x</text><actions/>'`
	var got struct {
		XMLName xml.Name `xml:"toast"`
		Visual  struct {
			Binding struct {
				Template string   `xml:"template,attr"`
				Text     []string `xml:"text"`
			} `xml:"binding"`
		} `xml:"visual"`
		Rest []struct{ XMLName xml.Name } `xml:",any"`
	}
	if err := xml.Unmarshal([]byte(toastXML(title, text)), &got); err != nil {
		t.Fatal(err)
	}
	b := got.Visual.Binding
	if b.Template != "ToastGeneric" || len(b.Text) != 2 || b.Text[0] != title || b.Text[1] != text || len(got.Rest) != 0 {
		t.Fatalf("toast = %+v", got)
	}
}

// Characters XML does not allow would make Windows refuse the whole text.
func TestToastXMLDropsControlCharacters(t *testing.T) {
	if err := xml.Unmarshal([]byte(toastXML("a\x00b", "c\x07\xffd")), new(struct{})); err != nil {
		t.Fatal(err)
	}
}
