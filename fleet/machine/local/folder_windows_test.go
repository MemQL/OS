package local

import (
	"path/filepath"
	"slices"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Nobody gets into the folder but this person, Windows and its administrators, and
// so it is with what is in it.
func TestWhoMayOpenTheFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fleet")
	if err := PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := (FileVault{Dir: dir}).Put("id", "sentinel"); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"S-1-5-18", "S-1-5-32-544", user.User.Sid.String()}
	slices.Sort(want)
	for _, name := range []string{dir, filepath.Join(dir, "key")} {
		security, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		list, _, err := security.DACL()
		if err != nil {
			t.Fatal(name, err)
		}
		var may []string
		for i := range uint32(list.AceCount) {
			var one *windows.ACCESS_ALLOWED_ACE
			if err := windows.GetAce(list, i, &one); err != nil || one.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
				t.Fatal(name, err, "another kind of entry")
			}
			may = append(may, (*windows.SID)(unsafe.Pointer(&one.SidStart)).String())
		}
		slices.Sort(may)
		if !slices.Equal(slices.Compact(may), want) {
			t.Errorf("%s: %q may open it, want %q", name, may, want)
		}
	}
}
