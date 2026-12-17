package anchor

import (
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/model"
)

func TestBackfillNumberedSanitizesLeakedAndMalformedAnchors(t *testing.T) {
	validID := "a_0f5540f9a356ec00517663c7e20d8bdf"
	unknownID := "a_b1bbba7856daa2855ec3ac1a234daa68"
	lookup := func(id string) (*model.Anchor, *model.Book, error) {
		if id == validID {
			return &model.Anchor{AnchorID: validID, Exact: "“神的主权”"}, &model.Book{Title: "传福音与神的主权"}, nil
		}
		return nil, nil, nil
	}

	input := "论点一[^" + validID + "?]，论点二（" + validID + "），未知（" + unknownID + "），以及 {{quote:" + validID + "}}。"
	out, anchorMap, ids, err := BackfillNumberedMarkdown(input, lookup)
	if err != nil {
		t.Fatalf("BackfillNumberedMarkdown failed: %v", err)
	}
	if strings.Contains(out, validID) || strings.Contains(out, unknownID) {
		t.Fatalf("leaked raw anchor ID in output:\n%s", out)
	}
	if strings.Contains(out, "（）") {
		t.Fatalf("left empty parens in output:\n%s", out)
	}
	if strings.Contains(out, "““神的主权””") {
		t.Fatalf("double-wrapped outer quotes:\n%s", out)
	}
	if len(ids) != 1 || ids[0] != validID || anchorMap["1"] != validID {
		t.Fatalf("unexpected anchorMap=%v ids=%v", anchorMap, ids)
	}
}

func TestBackfillCleansBackticksTruncatedIDsAndInnerQuotes(t *testing.T) {
	id := "a_0f5540f9a356ec00517663c7e20d8bdf"
	lookup := func(k string) (*model.Anchor, *model.Book, error) {
		if k == id {
			return &model.Anchor{AnchorID: id, Exact: "“成功”这个偶像是赶不走的。"}, &model.Book{Title: "诸神的面具"}, nil
		}
		return nil, nil, nil
	}
	input := "{{quote:" + id + "}} 论述`" + "[^" + id + "]`，截短摘要（a_1234abcd）应清除。"
	out, _, _, err := BackfillNumberedMarkdown(input, lookup)
	if err != nil {
		t.Fatalf("BackfillNumberedMarkdown failed: %v", err)
	}
	if strings.Contains(out, "`[^") || strings.Contains(out, "a_1234abcd") || strings.Contains(out, "““") {
		t.Fatalf("unexpected formatting artifact in:\n%s", out)
	}
	if !strings.Contains(out, "“‘成功’这个偶像是赶不走的。”") {
		t.Fatalf("expected inner quotes normalized to single quotes:\n%s", out)
	}
}
