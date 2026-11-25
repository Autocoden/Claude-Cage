package wslg

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func TestWSLgDistributionList(t *testing.T) {
	text := "\ufeffUbuntu-24.04\r\nCage-WSLg-Backup\r\ncage-wslg\r\n"
	utf16List := make([]byte, 0, len(text)*2)
	for _, unit := range utf16.Encode([]rune(text)) {
		utf16List = binary.LittleEndian.AppendUint16(utf16List, unit)
	}
	if !containsDistro(utf16List, distro) || !containsDistro([]byte(text), distro) {
		t.Fatal("did not detect the dedicated name in a Windows WSL listing")
	}
	if containsDistro([]byte("Ubuntu-24.04\r\nCage-WSLg-Backup\r\n"), distro) {
		t.Fatal("matched a different distro with a common prefix")
	}
}
