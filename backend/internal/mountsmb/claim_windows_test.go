package mountsmb

import "testing"

func TestANameIsClaimedOnce(t *testing.T) {
	first, free := claim("filex claim test")
	if !free {
		t.Fatal("somebody has it")
	}
	second, free := claim("FILEX claim test")
	second()
	if free {
		t.Error("two have it")
	}
	first()
	again, free := claim("filex claim test")
	defer again()
	if !free {
		t.Error("it was not given back")
	}
}
