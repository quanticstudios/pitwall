package claude

import (
	"os"

	"golang.org/x/sys/windows"
)

// ownFile reports whether f is a file of the user pitwall runs as. Windows
// gives a file that an elevated process makes to the Administrators group.
func ownFile(f *os.File) bool {
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return false
	}
	return owner.Equals(user.User.Sid) || token.IsElevated() && owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)
}
