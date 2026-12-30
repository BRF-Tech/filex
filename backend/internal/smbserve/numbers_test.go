package smbserve

import (
	"strconv"
	"testing"
)

func TestANumberStaysWithItsFile(t *testing.T) {
	var n numbers
	doc, fresh, in := n.at("d/report.docx"), n.at("d/new.tmp"), n.at("d/sub/a")
	if doc == fresh || doc == n.at("report.docx") || doc != n.at("d/report.docx") {
		t.Error("two files share a number, or one has two")
	}
	// An office program's save
	n.made("d/new.tmp")
	fresh = n.at("d/new.tmp")
	n.renamed("d/report.docx", "d/old.tmp")
	n.renamed("d/new.tmp", "d/report.docx")
	if n.at("d/old.tmp") != doc || n.at("d/report.docx") != fresh {
		t.Error("a number did not go with its file")
	}
	if now := n.at("d/new.tmp"); now == fresh || now == doc {
		t.Error("the name that was left has the number of the file that left it")
	}
	n.renamed("d", "e")
	if n.at("e/sub/a") != in || n.at("e/old.tmp") != n.at("e/old.tmp") {
		t.Error("what is in a renamed folder has another number")
	}
	if n.at("d/sub/a") == in {
		t.Error("a new folder's file has the number of one in the folder that had the name")
	}
	for i := range maxNumbers + 10 {
		n.made(strconv.Itoa(i))
	}
	if len(n.of) > maxNumbers {
		t.Errorf("%d are remembered", len(n.of))
	}
}
