package service

import "golang.org/x/sys/windows"

// CurrentUser is the account this process runs as, DOMAIN\name (a local account's domain is the
// machine's name), read from the process token: the environment's USERDOMAIN is not to be trusted
// for it (an OpenSSH session sets it to WORKGROUP, which Task Scheduler cannot map to an
// account). The SID when the name cannot be looked up; "" when the token cannot be read.
func CurrentUser() string {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	if name, domain, _, err := tu.User.Sid.LookupAccount(""); err == nil && name != "" {
		if domain == "" {
			return name
		}
		return domain + `\` + name
	}
	return tu.User.Sid.String()
}
