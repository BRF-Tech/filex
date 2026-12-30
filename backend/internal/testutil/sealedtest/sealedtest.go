// Package sealedtest makes what the server takes for an encrypted file, for
// the tests that need one and no key: a right header and a body that looks as
// random as ciphertext does.
package sealedtest

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"maps"
)

// File is an encrypted folder file (0x01) of 113+n bytes. The same name gives
// the same file, another name another key and nonce.
func File(name string, n int) string {
	h := make([]byte, 81, 97)
	copy(h, "filexe2e\x01")
	copy(h[9:], Random("key of "+name, 72))
	return string(append(h, make([]byte, 16)...)) + Random(name, n+16)
}

// Random is n bytes as good as random, the same for the same seed.
func Random(seed string, n int) string {
	var out []byte
	for i := uint64(0); len(out) < n; i++ {
		s := sha256.Sum256(binary.BigEndian.AppendUint64([]byte(seed), i))
		out = append(out, s[:]...)
	}
	return string(out[:n])
}

// Fxe is a single encrypted file (`.fxe`) whose content is n bytes.
func Fxe(name string, n int) string {
	h := fmt.Sprintf(`{"fmk":"wrapped","dek":"%x","chunk":20,"nonce":"AAAAAAAAAA==","size":%d}`, Random("key of "+name, 60), n)
	return "filexfxe\x01" + string(binary.BigEndian.AppendUint32(nil, uint32(len(h)))) + h + Random(name, n+16*max(1, (n+1<<20-1)>>20))
}

// VaultIndex is an index file of a vault, of the smallest size.
func VaultIndex(gen uint64) string {
	h := append([]byte("filexvlt\x01I"), make([]byte, 6)...)
	h = binary.BigEndian.AppendUint64(h, gen)
	return string(h) + Random("index", 65536-len(h))
}

// Text is what a program that knows nothing of the encryption writes.
const Text = "Bu satırları şifrelemeden haberi olmayan bir program yazdı: çok gizli bir şey.\n" +
	"And these are the readable lines that it wrote after them, in plain sight.\n"

// Changed is what becomes of the encrypted file f when such a program changes
// it: none of it is an encrypted file. Those of new are none under a new name
// either, which the server can tell without having seen f.
func Changed(f string) (all, new map[string]string) {
	at := 97 + (len(f)-97)/2
	new = map[string]string{
		"text after it":         f + Text,
		"text in the middle":    f[:at] + Text + f[min(len(f), at+len(Text)):],
		"text put in":           f[:at] + Text + f[at:],
		"zeros after it":        f + string(make([]byte, 300)),
		"its start and nothing": f[:60],
	}
	all = map[string]string{
		"a few bytes after it":      f + "x\n",
		"a zip after it":            f + Random("deflated", 900),
		"a few bytes in the middle": f[:at] + "abc" + f[at+3:],
		"less of it":                f[:len(f)-9],
	}
	maps.Copy(all, new)
	return all, new
}

// Stream is an encrypted folder file of the streamed form (0x02).
func Stream(name string, n int) string {
	f := []byte(File(name, n))
	f[8], f[76] = 2, 20
	clear(f[77:97])
	return string(f)
}
