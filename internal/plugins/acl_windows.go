package plugins

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

type tokenOwnerInfo struct {
	Owner *windows.SID
}

func processTokenOwners() (userSID *windows.SID, ownerSID *windows.SID, err error) {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	userSID = user.User.Sid
	var n uint32
	if err := windows.GetTokenInformation(tok, windows.TokenOwner, nil, 0, &n); err != nil && err != windows.ERROR_INSUFFICIENT_BUFFER {
		return userSID, nil, err
	}
	if n > 0 {
		buf := make([]byte, n)
		if err := windows.GetTokenInformation(tok, windows.TokenOwner, &buf[0], n, &n); err != nil {
			return userSID, nil, err
		}
		ownerSID = (*tokenOwnerInfo)(unsafe.Pointer(&buf[0])).Owner
	}
	return userSID, ownerSID, nil
}

func isProcessOwner(owner, userSID, ownerSID *windows.SID) bool {
	return owner != nil && (userSID.Equals(owner) || (ownerSID != nil && ownerSID.Equals(owner)))
}

func checkPrivate(path string, dir, created bool) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || st.IsDir() != dir || (!dir && !st.Mode().IsRegular()) {
		return fmt.Errorf("unsafe plugin storage object")
	}
	sid, ownerSID, err := processTokenOwners()
	if err != nil {
		return err
	}
	if created {
		flags := ""
		if dir {
			flags = "OICI"
		}
		sd, err := windows.SecurityDescriptorFromString("D:P(A;" + flags + ";FA;;;" + sid.String() + ")")
		if err != nil {
			return err
		}
		acl, _, err := sd.DACL()
		if err != nil {
			return err
		}
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
			return err
		}
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || !isProcessOwner(owner, sid, ownerSID) {
		return fmt.Errorf("unsafe plugin storage owner")
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		return fmt.Errorf("unsafe plugin storage ACL")
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if windows.GetAce(acl, 0, &ace) != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !sid.Equals((*windows.SID)(unsafe.Pointer(&ace.SidStart))) {
		return fmt.Errorf("plugin storage ACL must be user-private")
	}
	return nil
}

func checkStoreRoot(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return fmt.Errorf("unsafe plugin store")
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	userSID, ownerSID, err := processTokenOwners()
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || !isProcessOwner(owner, userSID, ownerSID) {
		return fmt.Errorf("unsafe plugin store owner")
	}
	return nil
}
