package regfile

import "testing"

func TestIsCloudTag(t *testing.T) {
	for tag, want := range map[uint32]bool{
		0x9000001A: true, 0x9000101A: true, 0x9000F01A: true,
		0: false, 0xA000000C: false, 0x80000013: false, 0x80000023: false,
	} {
		if got := isCloudTag(tag); got != want {
			t.Errorf("%#x: %v", tag, got)
		}
	}
}
