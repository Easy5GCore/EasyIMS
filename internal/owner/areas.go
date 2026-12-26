package owner

// Area is a part of the configuration EasyManager alone changes while it
// owns the node. Every write operation of the API is either in one of these
// areas or explicitly exempt (internal/api ownership_policy.go, and a test
// that fails for an operation nobody classified).
type Area string

// The owned areas.
const (
	AreaSite     Area = "site"     // the IMS site plan, addressing, bindings, deploy and watchdog
	AreaNetwork  Area = "network"  // host networking, firewall and routing
	AreaHA       Area = "ha"       // the high-availability pair
	AreaLink     Area = "link"     // the packet-core link, its profile and routing
	AreaDNS      Area = "dns"      // DNS publication and the handover to EasyDNS
	AreaPSTN     Area = "pstn"     // PSTN breakout and trunks
	AreaCharging Area = "charging" // charging (CHF and the records settings)
	AreaServices Area = "services" // the product config pages: SMS, MMS, MMTel, Wi-Fi, components and Advanced mode
	AreaBackup   Area = "backup"   // backup settings, schedules, targets and full backups
	AreaSystem   Area = "system"   // host name, time, TLS, log shipping, alerts and other settings
	AreaUpgrades Area = "upgrades" // operating-system updates
	AreaSecrets  Area = "secrets"  // stored secrets
)

// Areas lists the owned areas.
var Areas = []Area{AreaSite, AreaNetwork, AreaHA, AreaLink, AreaDNS, AreaPSTN, AreaCharging, AreaServices, AreaBackup, AreaSystem, AreaUpgrades, AreaSecrets}

// AreaNames lists the owned areas as strings.
func AreaNames() []string {
	out := make([]string, len(Areas))
	for i, a := range Areas {
		out[i] = string(a)
	}
	return out
}

// Label words an area for messages.
func (a Area) Label() string {
	switch a {
	case AreaSite:
		return "the IMS site"
	case AreaNetwork:
		return "the network settings"
	case AreaHA:
		return "high availability"
	case AreaLink:
		return "the packet-core link"
	case AreaDNS:
		return "DNS"
	case AreaPSTN:
		return "PSTN and trunks"
	case AreaCharging:
		return "charging"
	case AreaServices:
		return "the product settings"
	case AreaBackup:
		return "backups"
	case AreaSystem:
		return "the system settings"
	case AreaUpgrades:
		return "upgrades"
	case AreaSecrets:
		return "secrets"
	}
	return string(a)
}
