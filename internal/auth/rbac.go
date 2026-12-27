package auth

import "slices"

// Permission is a fine-grained capability checked by API operations.
type Permission string

// Permissions. Keep in sync with the UI (web/src/lib/permissions.ts).
const (
	PermSystemRead       Permission = "system.read"
	PermSystemWrite      Permission = "system.write"
	PermUsersManage      Permission = "users.manage"
	PermAuditRead        Permission = "audit.read"
	PermServicesRead     Permission = "services.read"
	PermServicesControl  Permission = "services.control"
	PermLogsRead         Permission = "logs.read"
	PermConfigRead       Permission = "config.read"
	PermConfigWrite      Permission = "config.write"
	PermConfigAdvanced   Permission = "config.advanced"
	PermSubscribersRead  Permission = "subscribers.read"
	PermSubscribersWrite Permission = "subscribers.write"
	// PermSubscribersDeregister ends a subscriber's IMS registration from
	// the network side (the HSS's Registration-Termination-Request).
	PermSubscribersDeregister Permission = "subscribers.deregister"
	PermSecretsExport         Permission = "secrets.export"
	PermNetworkRead           Permission = "network.read"
	PermNetworkWrite          Permission = "network.write"
	PermJobsRead              Permission = "jobs.read"
	// SMS (ADR-0027): the log and queue without message text, acting on
	// the queue and sending test messages, and reading message text.
	PermSMSRead    Permission = "sms.read"
	PermSMSManage  Permission = "sms.manage"
	PermSMSContent Permission = "sms.content"
	// PermSMSSend sends SMS from EasyIMS (ADR-0039) and manages the
	// recipient lists and the sending settings.
	PermSMSSend Permission = "sms.send"
	// MMS (ADR-0030): the message log without content, acting on the
	// queue, phones' MMS identities and test messages, and reading content.
	PermMMSRead    Permission = "mms.read"
	PermMMSManage  Permission = "mms.manage"
	PermMMSContent Permission = "mms.content"
	// Backups (ADR-0032): full backups hold every secret, the encryption
	// key included; subscriber backups hold subscribers' keys.
	PermBackupFull        Permission = "backup.full"
	PermBackupSubscribers Permission = "backup.subscribers"
	// Call records (ADR-0036): who called whom and for how long, and
	// downloading that as CSV.
	PermCDRRead   Permission = "cdr.read"
	PermCDRExport Permission = "cdr.export"
	// The built-in test phone (ADR-0037): its results, and its settings,
	// manual runs and the reset of its test lines.
	PermTestPhoneRead   Permission = "testphone.read"
	PermTestPhoneManage Permission = "testphone.manage"
	// PermVoicemailContent plays, downloads and deletes voicemail messages
	// and shows who left them (ADR-0033).
	PermVoicemailContent Permission = "voicemail.content"
	// PermSystemPower reboots the host and installs or rolls back a release. Admin only.
	PermSystemPower Permission = "system.power"
	// PermDiagRun runs the node's diagnostic tools (ping, traceroute, dig, port checks,
	// interface and socket dumps, journal reads, a packet capture) and builds and downloads
	// the support bundle. A capture holds subscriber traffic and a bundle holds the
	// configuration, so it is admin and operator only.
	PermDiagRun Permission = "diag.run"
	// PermHARead views the high-availability status (viewer and up);
	// PermHAWrite switches the pair over, sets maintenance mode and pairs
	// nodes. Admin only.
	PermHARead  Permission = "ha.read"
	PermHAWrite Permission = "ha.write"
)

// AllPermissions lists every permission with a description.
var AllPermissions = []struct {
	Name        Permission `json:"name"`
	Description string     `json:"description"`
}{
	{PermSystemRead, "View system status and settings"},
	{PermSystemWrite, "Change system settings"},
	{PermUsersManage, "Manage users, roles and API tokens"},
	{PermAuditRead, "Read the audit log"},
	{PermServicesRead, "View service status"},
	{PermServicesControl, "Start, stop, restart and reload services"},
	{PermLogsRead, "Read service logs"},
	{PermConfigRead, "View component configuration"},
	{PermConfigWrite, "Change component settings through the GUI"},
	{PermConfigAdvanced, "Edit configuration files directly (Advanced mode)"},
	{PermSubscribersRead, "View subscribers"},
	{PermSubscribersWrite, "Create, change and delete subscribers"},
	{PermSubscribersDeregister, "De-register a subscriber's phones from the IMS (blocking one also needs subscribers.write)"},
	{PermSecretsExport, "Export secret material (subscriber keys)"},
	{PermNetworkRead, "View host networking"},
	{PermNetworkWrite, "Change host networking and firewall"},
	{PermJobsRead, "View jobs and workflow progress"},
	{PermSMSRead, "View the SMS log, queue and status (without message text)"},
	{PermSMSManage, "Retry and cancel waiting SMS, and send test messages"},
	{PermSMSContent, "Read the text of SMS messages (every reveal is audited)"},
	{PermSMSSend, "Send SMS from EasyIMS to subscribers (one number, a list or everyone), and manage recipient lists and the sending limits; every send is audited"},
	{PermMMSRead, "View the MMS log, queue, status and phones' MMS settings (without message content)"},
	{PermMMSManage, "Resend and delete waiting picture messages, issue phones' MMS links, and send test messages"},
	{PermMMSContent, "Read the subject and content of picture messages (every reveal is audited)"},
	{PermBackupFull, "Create, download and restore full EasyIMS backups (they hold every secret, including the encryption key)"},
	{PermBackupSubscribers, "Create and download subscriber backups (they hold subscriber keys); restoring one also needs subscribers.write"},
	{PermCDRRead, "View call records and usage reports (they name callers and the numbers they called)"},
	{PermCDRExport, "Download call records as CSV (every download is audited)"},
	{PermTestPhoneRead, "View the built-in test phone's results and the SIP messages of its test calls"},
	{PermTestPhoneManage, "Change the built-in test phone's settings, run it now, and reset its test lines"},
	{PermVoicemailContent, "Play, download and delete voicemail messages and see who left them (every access is audited)"},
	{PermSystemPower, "Reboot the host and install or roll back a release (ends every call and registration; every reboot and upgrade is audited)"},
	{PermDiagRun, "Run the diagnostic tools (ping, traceroute, dig, port check, packet capture, journal reads) and build and download the support bundle (a capture holds subscriber traffic)"},
	{PermHARead, "View the high-availability status of the IMS pair"},
	{PermHAWrite, "Switch the IMS pair over, set maintenance mode, pair and unpair nodes (a switchover moves the service addresses and ends calls in progress)"},
}

// BuiltinRole describes a role created at first start.
type BuiltinRole struct {
	Name        string
	Description string
	Permissions []Permission
}

// BuiltinRoles are seeded on first start; they can't be deleted.
var BuiltinRoles = []BuiltinRole{
	{
		Name:        "admin",
		Description: "Full control, including users and Advanced mode",
		Permissions: allPerms(),
	},
	{
		Name:        "operator",
		Description: "Day-to-day operation: services, settings, subscribers, network",
		Permissions: []Permission{
			PermSystemRead, PermAuditRead, PermServicesRead, PermServicesControl, PermLogsRead,
			PermConfigRead, PermConfigWrite, PermSubscribersRead, PermSubscribersWrite, PermSubscribersDeregister,
			PermNetworkRead, PermNetworkWrite, PermJobsRead, PermSMSRead, PermSMSManage, PermCDRRead, PermCDRExport, PermTestPhoneRead, PermTestPhoneManage,
			PermMMSRead, PermMMSManage, PermHARead, PermDiagRun,
		},
	},
	{
		Name:        "viewer",
		Description: "Read-only access",
		Permissions: []Permission{
			PermSystemRead, PermServicesRead, PermLogsRead, PermConfigRead,
			PermSubscribersRead, PermNetworkRead, PermJobsRead, PermSMSRead, PermCDRRead, PermTestPhoneRead, PermMMSRead, PermHARead,
		},
	},
}

func allPerms() []Permission {
	out := make([]Permission, 0, len(AllPermissions))
	for _, p := range AllPermissions {
		out = append(out, p.Name)
	}
	return out
}

// ValidPermission reports whether p is a known permission.
func ValidPermission(p Permission) bool {
	return slices.Contains(allPerms(), p)
}
