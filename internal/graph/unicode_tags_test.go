package graph

import "testing"

func TestExtractItalianAndUnicodeTagsAndCaseInsensitiveWiki(t *testing.T) {
	body := "Note su #città, #perché, #università e #qualità. Link [[Note.MD]].\n"
	refs := Extract("progetti/test.md", body, nil)
	got := map[string]bool{}
	for _, r := range refs {
		got[r.Target] = true
	}
	for _, want := range []string{"tag:città", "tag:perché", "tag:università", "tag:qualità", "wiki:note"} {
		if !got[want] {
			t.Errorf("missing expected ref %q in %+v", want, refs)
		}
	}
}
