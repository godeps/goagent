//go:build windows

package platform

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func userSID() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return u.User.Sid, nil
}

// Create the profile with a protected, inheritable ACL from the first instant
// it exists. Never chmod a Windows path or silently adopt shared directories.
func PrivateDir(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	sid, err := userSID()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + sid.String() + "D:P(A;OICI;FA;;;" + sid.String() + ")(A;OICI;FA;;;SY)")
	if err != nil {
		return err
	}
	attr := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err = windows.CreateDirectory(name, &attr); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || !Private(path, st) {
		return errors.New("connection directory must have a private Windows ACL and not be a reparse point")
	}
	return nil
}

// Windows POSIX mode bits are synthetic. Inspect the actual DACL and owner on
// a non-following handle; accept only the current user and LocalSystem ACEs.
func Private(path string, info os.FileInfo) bool {
	if info == nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	sid, err := userSID()
	if err != nil {
		return false
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var attr windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &attr) != nil || attr.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (attr.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != info.IsDir() || (!info.IsDir() && attr.NumberOfLinks != 1) {
		return false
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return false
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil || (!owner.Equals(sid) && !owner.Equals(system) && !owner.Equals(admins)) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return false
	}
	allowed := false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace == nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return false
		}
		who := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !who.IsValid() || (!who.Equals(sid) && !who.Equals(system)) {
			return false
		}
		if who.Equals(sid) && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 {
			allowed = true
		}
	}
	return allowed
}
