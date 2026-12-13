package wire

// The Diameter dictionary: the base protocol (RFC 6733), credit control
// (RFC 4006, Ro), and the 3GPP applications the IMS core uses: Cx/Dx
// (TS 29.229), Sh (TS 29.329), Rx (TS 29.214) and charging (TS 32.299).
// AVPs not listed are shown as text or hex.

// AVP data types.
const (
	tOctets   = "OctetString"
	tUTF8     = "UTF8String"
	tIdent    = "DiameterIdentity"
	tU32      = "Unsigned32"
	tI32      = "Integer32"
	tU64      = "Unsigned64"
	tI64      = "Integer64"
	tAddr     = "Address"
	tTime     = "Time"
	tGrouped  = "Grouped"
	tEnum     = "Enumerated"
	tIPv4     = "IPv4Address" // Framed-IP-Address: a bare 4-byte address
	tIPFilter = "IPFilterRule"
)

// Vendor3GPP is the 3GPP vendor id.
const Vendor3GPP = 10415

type avpKey struct{ vendor, code uint32 }

type avpDef struct {
	name string
	typ  string
	enum map[uint32]string
	// secret AVPs carry authentication vectors or keys: their content is
	// never stored or shown.
	secret bool
}

var avpDict = map[avpKey]avpDef{
	// Base protocol
	{0, 1}:   {name: "User-Name", typ: tUTF8},
	{0, 8}:   {name: "Framed-IP-Address", typ: tIPv4},
	{0, 25}:  {name: "Class", typ: tOctets},
	{0, 27}:  {name: "Session-Timeout", typ: tU32},
	{0, 33}:  {name: "Proxy-State", typ: tOctets},
	{0, 44}:  {name: "Accounting-Session-Id", typ: tOctets},
	{0, 55}:  {name: "Event-Timestamp", typ: tTime},
	{0, 85}:  {name: "Acct-Interim-Interval", typ: tU32},
	{0, 97}:  {name: "Framed-IPv6-Prefix", typ: tOctets},
	{0, 257}: {name: "Host-IP-Address", typ: tAddr},
	{0, 258}: {name: "Auth-Application-Id", typ: tU32},
	{0, 259}: {name: "Acct-Application-Id", typ: tU32},
	{0, 260}: {name: "Vendor-Specific-Application-Id", typ: tGrouped},
	{0, 261}: {name: "Redirect-Host-Usage", typ: tEnum, enum: map[uint32]string{0: "DONT_CACHE", 1: "ALL_SESSION", 2: "ALL_REALM", 3: "REALM_AND_APPLICATION", 4: "ALL_APPLICATION", 5: "ALL_HOST", 6: "ALL_USER"}},
	{0, 262}: {name: "Redirect-Max-Cache-Time", typ: tU32},
	{0, 263}: {name: "Session-Id", typ: tUTF8},
	{0, 264}: {name: "Origin-Host", typ: tIdent},
	{0, 265}: {name: "Supported-Vendor-Id", typ: tU32},
	{0, 266}: {name: "Vendor-Id", typ: tU32},
	{0, 267}: {name: "Firmware-Revision", typ: tU32},
	{0, 268}: {name: "Result-Code", typ: tU32},
	{0, 269}: {name: "Product-Name", typ: tUTF8},
	{0, 273}: {name: "Disconnect-Cause", typ: tEnum, enum: map[uint32]string{0: "REBOOTING", 1: "BUSY", 2: "DO_NOT_WANT_TO_TALK_TO_YOU"}},
	{0, 274}: {name: "Auth-Request-Type", typ: tEnum, enum: map[uint32]string{1: "AUTHENTICATE_ONLY", 2: "AUTHORIZE_ONLY", 3: "AUTHORIZE_AUTHENTICATE"}},
	{0, 276}: {name: "Auth-Grace-Period", typ: tU32},
	{0, 277}: {name: "Auth-Session-State", typ: tEnum, enum: map[uint32]string{0: "STATE_MAINTAINED", 1: "NO_STATE_MAINTAINED"}},
	{0, 278}: {name: "Origin-State-Id", typ: tU32},
	{0, 279}: {name: "Failed-AVP", typ: tGrouped},
	{0, 280}: {name: "Proxy-Host", typ: tIdent},
	{0, 281}: {name: "Error-Message", typ: tUTF8},
	{0, 282}: {name: "Route-Record", typ: tIdent},
	{0, 283}: {name: "Destination-Realm", typ: tIdent},
	{0, 284}: {name: "Proxy-Info", typ: tGrouped},
	{0, 285}: {name: "Re-Auth-Request-Type", typ: tEnum, enum: map[uint32]string{0: "AUTHORIZE_ONLY", 1: "AUTHORIZE_AUTHENTICATE"}},
	{0, 287}: {name: "Accounting-Sub-Session-Id", typ: tU64},
	{0, 291}: {name: "Authorization-Lifetime", typ: tU32},
	{0, 292}: {name: "Redirect-Host", typ: tUTF8},
	{0, 293}: {name: "Destination-Host", typ: tIdent},
	{0, 294}: {name: "Error-Reporting-Host", typ: tIdent},
	{0, 295}: {name: "Termination-Cause", typ: tEnum, enum: map[uint32]string{1: "DIAMETER_LOGOUT", 2: "SERVICE_NOT_PROVIDED", 3: "BAD_ANSWER", 4: "ADMINISTRATIVE", 5: "LINK_BROKEN", 6: "AUTH_EXPIRED", 7: "USER_MOVED", 8: "SESSION_TIMEOUT"}},
	{0, 296}: {name: "Origin-Realm", typ: tIdent},
	{0, 297}: {name: "Experimental-Result", typ: tGrouped},
	{0, 298}: {name: "Experimental-Result-Code", typ: tU32},
	{0, 299}: {name: "Inband-Security-Id", typ: tU32},
	{0, 480}: {name: "Accounting-Record-Type", typ: tEnum, enum: map[uint32]string{1: "EVENT_RECORD", 2: "START_RECORD", 3: "INTERIM_RECORD", 4: "STOP_RECORD"}},
	{0, 485}: {name: "Accounting-Record-Number", typ: tU32},
	// Digest (RFC 4740)
	{0, 104}: {name: "Digest-Realm", typ: tUTF8},
	{0, 110}: {name: "Digest-Algorithm", typ: tUTF8},
	{0, 111}: {name: "Digest-Auth-Param", typ: tUTF8},
	{0, 113}: {name: "Digest-QoP", typ: tUTF8},
	{0, 121}: {name: "Digest-HA1", typ: tOctets, secret: true},
	// Credit control (RFC 4006)
	{0, 411}: {name: "CC-Correlation-Id", typ: tOctets},
	{0, 412}: {name: "CC-Input-Octets", typ: tU64},
	{0, 413}: {name: "CC-Money", typ: tGrouped},
	{0, 414}: {name: "CC-Output-Octets", typ: tU64},
	{0, 415}: {name: "CC-Request-Number", typ: tU32},
	{0, 416}: {name: "CC-Request-Type", typ: tEnum, enum: map[uint32]string{1: "INITIAL_REQUEST", 2: "UPDATE_REQUEST", 3: "TERMINATION_REQUEST", 4: "EVENT_REQUEST"}},
	{0, 417}: {name: "CC-Service-Specific-Units", typ: tU64},
	{0, 418}: {name: "CC-Session-Failover", typ: tEnum, enum: map[uint32]string{0: "FAILOVER_NOT_SUPPORTED", 1: "FAILOVER_SUPPORTED"}},
	{0, 419}: {name: "CC-Sub-Session-Id", typ: tU64},
	{0, 420}: {name: "CC-Time", typ: tU32},
	{0, 421}: {name: "CC-Total-Octets", typ: tU64},
	{0, 422}: {name: "Check-Balance-Result", typ: tEnum, enum: map[uint32]string{0: "ENOUGH_CREDIT", 1: "NO_CREDIT"}},
	{0, 423}: {name: "Cost-Information", typ: tGrouped},
	{0, 424}: {name: "Cost-Unit", typ: tUTF8},
	{0, 425}: {name: "Currency-Code", typ: tU32},
	{0, 426}: {name: "Credit-Control", typ: tEnum, enum: map[uint32]string{0: "CREDIT_AUTHORIZATION", 1: "RE_AUTHORIZATION"}},
	{0, 427}: {name: "Credit-Control-Failure-Handling", typ: tEnum, enum: map[uint32]string{0: "TERMINATE", 1: "CONTINUE", 2: "RETRY_AND_TERMINATE"}},
	{0, 428}: {name: "Direct-Debiting-Failure-Handling", typ: tEnum, enum: map[uint32]string{0: "TERMINATE_OR_BUFFER", 1: "CONTINUE"}},
	{0, 429}: {name: "Exponent", typ: tI32},
	{0, 430}: {name: "Final-Unit-Indication", typ: tGrouped},
	{0, 431}: {name: "Granted-Service-Unit", typ: tGrouped},
	{0, 432}: {name: "Rating-Group", typ: tU32},
	{0, 433}: {name: "Redirect-Address-Type", typ: tEnum, enum: map[uint32]string{0: "IPV4_ADDRESS", 1: "IPV6_ADDRESS", 2: "URL", 3: "SIP_URI"}},
	{0, 434}: {name: "Redirect-Server", typ: tGrouped},
	{0, 435}: {name: "Redirect-Server-Address", typ: tUTF8},
	{0, 436}: {name: "Requested-Action", typ: tEnum, enum: map[uint32]string{0: "DIRECT_DEBITING", 1: "REFUND_ACCOUNT", 2: "CHECK_BALANCE", 3: "PRICE_ENQUIRY"}},
	{0, 437}: {name: "Requested-Service-Unit", typ: tGrouped},
	{0, 438}: {name: "Restriction-Filter-Rule", typ: tIPFilter},
	{0, 439}: {name: "Service-Identifier", typ: tU32},
	{0, 440}: {name: "Service-Parameter-Info", typ: tGrouped},
	{0, 441}: {name: "Service-Parameter-Type", typ: tU32},
	{0, 442}: {name: "Service-Parameter-Value", typ: tOctets},
	{0, 443}: {name: "Subscription-Id", typ: tGrouped},
	{0, 444}: {name: "Subscription-Id-Data", typ: tUTF8},
	{0, 445}: {name: "Unit-Value", typ: tGrouped},
	{0, 446}: {name: "Used-Service-Unit", typ: tGrouped},
	{0, 447}: {name: "Value-Digits", typ: tI64},
	{0, 448}: {name: "Validity-Time", typ: tU32},
	{0, 449}: {name: "Final-Unit-Action", typ: tEnum, enum: map[uint32]string{0: "TERMINATE", 1: "REDIRECT", 2: "RESTRICT_ACCESS"}},
	{0, 450}: {name: "Subscription-Id-Type", typ: tEnum, enum: map[uint32]string{0: "END_USER_E164", 1: "END_USER_IMSI", 2: "END_USER_SIP_URI", 3: "END_USER_NAI", 4: "END_USER_PRIVATE"}},
	{0, 451}: {name: "Tariff-Time-Change", typ: tTime},
	{0, 452}: {name: "Tariff-Change-Usage", typ: tEnum, enum: map[uint32]string{0: "UNIT_BEFORE_TARIFF_CHANGE", 1: "UNIT_AFTER_TARIFF_CHANGE", 2: "UNIT_INDETERMINATE"}},
	{0, 453}: {name: "G-S-U-Pool-Identifier", typ: tU32},
	{0, 454}: {name: "CC-Unit-Type", typ: tEnum, enum: map[uint32]string{0: "TIME", 1: "MONEY", 2: "TOTAL-OCTETS", 3: "INPUT-OCTETS", 4: "OUTPUT-OCTETS", 5: "SERVICE-SPECIFIC-UNITS"}},
	{0, 455}: {name: "Multiple-Services-Indicator", typ: tEnum, enum: map[uint32]string{0: "NOT_SUPPORTED", 1: "SUPPORTED"}},
	{0, 456}: {name: "Multiple-Services-Credit-Control", typ: tGrouped},
	{0, 457}: {name: "G-S-U-Pool-Reference", typ: tGrouped},
	{0, 458}: {name: "User-Equipment-Info", typ: tGrouped},
	{0, 459}: {name: "User-Equipment-Info-Type", typ: tEnum, enum: map[uint32]string{0: "IMEISV", 1: "MAC", 2: "EUI64", 3: "MODIFIED_EUI64"}},
	{0, 460}: {name: "User-Equipment-Info-Value", typ: tOctets},
	{0, 461}: {name: "Service-Context-Id", typ: tUTF8},
	// Cx/Dx (TS 29.229)
	{Vendor3GPP, 600}: {name: "Visited-Network-Identifier", typ: tOctets},
	{Vendor3GPP, 601}: {name: "Public-Identity", typ: tUTF8},
	{Vendor3GPP, 602}: {name: "Server-Name", typ: tUTF8},
	{Vendor3GPP, 603}: {name: "Server-Capabilities", typ: tGrouped},
	{Vendor3GPP, 604}: {name: "Mandatory-Capability", typ: tU32},
	{Vendor3GPP, 605}: {name: "Optional-Capability", typ: tU32},
	{Vendor3GPP, 606}: {name: "User-Data", typ: tOctets},
	{Vendor3GPP, 607}: {name: "SIP-Number-Auth-Items", typ: tU32},
	{Vendor3GPP, 608}: {name: "SIP-Authentication-Scheme", typ: tUTF8},
	{Vendor3GPP, 609}: {name: "SIP-Authenticate", typ: tOctets, secret: true},
	{Vendor3GPP, 610}: {name: "SIP-Authorization", typ: tOctets, secret: true},
	{Vendor3GPP, 611}: {name: "SIP-Authentication-Context", typ: tOctets},
	{Vendor3GPP, 612}: {name: "SIP-Auth-Data-Item", typ: tGrouped},
	{Vendor3GPP, 613}: {name: "SIP-Item-Number", typ: tU32},
	{Vendor3GPP, 614}: {name: "Server-Assignment-Type", typ: tEnum, enum: map[uint32]string{0: "NO_ASSIGNMENT", 1: "REGISTRATION", 2: "RE_REGISTRATION", 3: "UNREGISTERED_USER", 4: "TIMEOUT_DEREGISTRATION", 5: "USER_DEREGISTRATION", 6: "TIMEOUT_DEREGISTRATION_STORE_SERVER_NAME", 7: "USER_DEREGISTRATION_STORE_SERVER_NAME", 8: "ADMINISTRATIVE_DEREGISTRATION", 9: "AUTHENTICATION_FAILURE", 10: "AUTHENTICATION_TIMEOUT", 11: "DEREGISTRATION_TOO_MUCH_DATA", 12: "AAA_USER_DATA_REQUEST", 13: "PGW_UPDATE", 14: "RESTORATION"}},
	{Vendor3GPP, 615}: {name: "Deregistration-Reason", typ: tGrouped},
	{Vendor3GPP, 616}: {name: "Reason-Code", typ: tEnum, enum: map[uint32]string{0: "PERMANENT_TERMINATION", 1: "NEW_SERVER_ASSIGNED", 2: "SERVER_CHANGE", 3: "REMOVE_S-CSCF"}},
	{Vendor3GPP, 617}: {name: "Reason-Info", typ: tUTF8},
	{Vendor3GPP, 618}: {name: "Charging-Information", typ: tGrouped},
	{Vendor3GPP, 619}: {name: "Primary-Event-Charging-Function-Name", typ: tUTF8},
	{Vendor3GPP, 621}: {name: "Primary-Charging-Collection-Function-Name", typ: tUTF8},
	{Vendor3GPP, 623}: {name: "User-Authorization-Type", typ: tEnum, enum: map[uint32]string{0: "REGISTRATION", 1: "DE_REGISTRATION", 2: "REGISTRATION_AND_CAPABILITIES"}},
	{Vendor3GPP, 624}: {name: "User-Data-Already-Available", typ: tEnum, enum: map[uint32]string{0: "USER_DATA_NOT_AVAILABLE", 1: "USER_DATA_ALREADY_AVAILABLE"}},
	{Vendor3GPP, 625}: {name: "Confidentiality-Key", typ: tOctets, secret: true},
	{Vendor3GPP, 626}: {name: "Integrity-Key", typ: tOctets, secret: true},
	{Vendor3GPP, 628}: {name: "Supported-Features", typ: tGrouped},
	{Vendor3GPP, 629}: {name: "Feature-List-ID", typ: tU32},
	{Vendor3GPP, 630}: {name: "Feature-List", typ: tU32},
	{Vendor3GPP, 631}: {name: "Supported-Applications", typ: tGrouped},
	{Vendor3GPP, 632}: {name: "Associated-Identities", typ: tGrouped},
	{Vendor3GPP, 633}: {name: "Originating-Request", typ: tEnum, enum: map[uint32]string{0: "ORIGINATING"}},
	{Vendor3GPP, 634}: {name: "Wildcarded-Public-Identity", typ: tUTF8},
	{Vendor3GPP, 635}: {name: "SIP-Digest-Authenticate", typ: tGrouped},
	{Vendor3GPP, 637}: {name: "UAR-Flags", typ: tU32},
	{Vendor3GPP, 638}: {name: "Loose-Route-Indication", typ: tEnum, enum: map[uint32]string{0: "LOOSE_ROUTE_NOT_REQUIRED", 1: "LOOSE_ROUTE_REQUIRED"}},
	{Vendor3GPP, 639}: {name: "SCSCF-Restoration-Info", typ: tGrouped},
	{Vendor3GPP, 640}: {name: "Path", typ: tOctets},
	{Vendor3GPP, 641}: {name: "Contact", typ: tOctets},
	{Vendor3GPP, 642}: {name: "Subscription-Info", typ: tGrouped},
	{Vendor3GPP, 643}: {name: "Call-ID-SIP-Header", typ: tOctets},
	{Vendor3GPP, 644}: {name: "From-SIP-Header", typ: tOctets},
	{Vendor3GPP, 645}: {name: "To-SIP-Header", typ: tOctets},
	{Vendor3GPP, 646}: {name: "Record-Route", typ: tOctets},
	{Vendor3GPP, 647}: {name: "Associated-Registered-Identities", typ: tGrouped},
	{Vendor3GPP, 648}: {name: "Multiple-Registration-Indication", typ: tEnum, enum: map[uint32]string{0: "NOT_MULTIPLE_REGISTRATION", 1: "MULTIPLE_REGISTRATION"}},
	{Vendor3GPP, 649}: {name: "Restoration-Info", typ: tGrouped},
	{Vendor3GPP, 653}: {name: "LIA-Flags", typ: tU32},
	{Vendor3GPP, 655}: {name: "SAR-Flags", typ: tU32},
	// Sh (TS 29.329)
	{Vendor3GPP, 700}: {name: "User-Identity", typ: tGrouped},
	{Vendor3GPP, 701}: {name: "MSISDN", typ: tOctets},
	{Vendor3GPP, 702}: {name: "User-Data", typ: tOctets},
	{Vendor3GPP, 703}: {name: "Data-Reference", typ: tEnum, enum: map[uint32]string{0: "RepositoryData", 10: "IMSPublicIdentity", 11: "IMSUserState", 12: "S-CSCFName", 13: "InitialFilterCriteria", 14: "LocationInformation", 15: "UserState", 16: "ChargingInformation", 17: "MSISDN", 18: "PSIActivation", 19: "DSAI", 21: "ServiceLevelTraceInfo", 22: "IPAddressSecureBindingInformation", 23: "ServicePriorityLevel", 24: "SMSRegistrationInfo", 25: "UEReachabilityForIP", 26: "TADSinformation", 27: "STN-SR", 28: "UE-SRVCC-Capability", 29: "ExtendedPriority", 30: "CSRN", 31: "ReferenceLocationInformation", 32: "IMSI", 33: "IMSPrivateUserIdentity"}},
	{Vendor3GPP, 704}: {name: "Service-Indication", typ: tOctets},
	{Vendor3GPP, 705}: {name: "Subs-Req-Type", typ: tEnum, enum: map[uint32]string{0: "Subscribe", 1: "Unsubscribe"}},
	{Vendor3GPP, 706}: {name: "Requested-Domain", typ: tEnum, enum: map[uint32]string{0: "CS-Domain", 1: "PS-Domain"}},
	{Vendor3GPP, 708}: {name: "Identity-Set", typ: tEnum, enum: map[uint32]string{0: "ALL_IDENTITIES", 1: "REGISTERED_IDENTITIES", 2: "IMPLICIT_IDENTITIES", 3: "ALIAS_IDENTITIES"}},
	{Vendor3GPP, 709}: {name: "Expiry-Time", typ: tTime},
	{Vendor3GPP, 710}: {name: "Send-Data-Indication", typ: tEnum, enum: map[uint32]string{0: "USER_DATA_NOT_REQUESTED", 1: "USER_DATA_REQUESTED"}},
	{Vendor3GPP, 715}: {name: "Repository-Data-ID", typ: tGrouped},
	{Vendor3GPP, 716}: {name: "Sequence-Number", typ: tU32},
	// Rx (TS 29.214)
	{Vendor3GPP, 500}: {name: "Abort-Cause", typ: tEnum, enum: map[uint32]string{0: "BEARER_RELEASED", 1: "INSUFFICIENT_SERVER_RESOURCES", 2: "INSUFFICIENT_BEARER_RESOURCES", 3: "PS_TO_CS_HANDOVER", 4: "SPONSORED_DATA_CONNECTIVITY_DISALLOWED"}},
	{Vendor3GPP, 501}: {name: "Access-Network-Charging-Address", typ: tAddr},
	{Vendor3GPP, 502}: {name: "Access-Network-Charging-Identifier", typ: tGrouped},
	{Vendor3GPP, 503}: {name: "Access-Network-Charging-Identifier-Value", typ: tOctets},
	{Vendor3GPP, 504}: {name: "AF-Application-Identifier", typ: tOctets},
	{Vendor3GPP, 505}: {name: "AF-Charging-Identifier", typ: tOctets},
	{Vendor3GPP, 507}: {name: "Flow-Description", typ: tIPFilter},
	{Vendor3GPP, 509}: {name: "Flow-Number", typ: tU32},
	{Vendor3GPP, 510}: {name: "Flows", typ: tGrouped},
	{Vendor3GPP, 511}: {name: "Flow-Status", typ: tEnum, enum: map[uint32]string{0: "ENABLED-UPLINK", 1: "ENABLED-DOWNLINK", 2: "ENABLED", 3: "DISABLED", 4: "REMOVED"}},
	{Vendor3GPP, 512}: {name: "Flow-Usage", typ: tEnum, enum: map[uint32]string{0: "NO_INFORMATION", 1: "RTCP", 2: "AF_SIGNALLING"}},
	{Vendor3GPP, 513}: {name: "Specific-Action", typ: tEnum, enum: map[uint32]string{1: "CHARGING_CORRELATION_EXCHANGE", 2: "INDICATION_OF_LOSS_OF_BEARER", 3: "INDICATION_OF_RECOVERY_OF_BEARER", 4: "INDICATION_OF_RELEASE_OF_BEARER", 6: "IP-CAN_CHANGE", 7: "INDICATION_OF_OUT_OF_CREDIT", 8: "INDICATION_OF_SUCCESSFUL_RESOURCES_ALLOCATION", 9: "INDICATION_OF_FAILED_RESOURCES_ALLOCATION", 10: "INDICATION_OF_LIMITED_PCC_DEPLOYMENT", 11: "USAGE_REPORT", 12: "ACCESS_NETWORK_INFO_REPORT"}},
	// TS 29.214 table 5.3.0 (these were one code too low: 514 is not an Rx AVP)
	{Vendor3GPP, 515}:  {name: "Max-Requested-Bandwidth-DL", typ: tU32},
	{Vendor3GPP, 516}:  {name: "Max-Requested-Bandwidth-UL", typ: tU32},
	{Vendor3GPP, 517}:  {name: "Media-Component-Description", typ: tGrouped},
	{Vendor3GPP, 518}:  {name: "Media-Component-Number", typ: tU32},
	{Vendor3GPP, 519}:  {name: "Media-Sub-Component", typ: tGrouped},
	{Vendor3GPP, 520}:  {name: "Media-Type", typ: tEnum, enum: map[uint32]string{0: "AUDIO", 1: "VIDEO", 2: "DATA", 3: "APPLICATION", 4: "CONTROL", 5: "TEXT", 6: "MESSAGE", 0xFFFFFFFF: "OTHER"}},
	{Vendor3GPP, 521}:  {name: "RR-Bandwidth", typ: tU32},
	{Vendor3GPP, 522}:  {name: "RS-Bandwidth", typ: tU32},
	{Vendor3GPP, 523}:  {name: "SIP-Forking-Indication", typ: tEnum, enum: map[uint32]string{0: "SINGLE_DIALOGUE", 1: "SEVERAL_DIALOGUES"}},
	{Vendor3GPP, 524}:  {name: "Codec-Data", typ: tOctets},
	{Vendor3GPP, 525}:  {name: "Service-URN", typ: tOctets},
	{Vendor3GPP, 526}:  {name: "Acceptable-Service-Info", typ: tGrouped},
	{Vendor3GPP, 527}:  {name: "Service-Info-Status", typ: tEnum, enum: map[uint32]string{0: "FINAL_SERVICE_INFORMATION", 1: "PRELIMINARY_SERVICE_INFORMATION"}},
	{Vendor3GPP, 529}:  {name: "AF-Signalling-Protocol", typ: tEnum, enum: map[uint32]string{0: "NO_INFORMATION", 1: "SIP"}},
	{Vendor3GPP, 533}:  {name: "Rx-Request-Type", typ: tEnum, enum: map[uint32]string{0: "INITIAL_REQUEST", 1: "UPDATE_REQUEST", 2: "PCSCF_RESTORATION"}},
	{Vendor3GPP, 534}:  {name: "Min-Requested-Bandwidth-DL", typ: tU32},
	{Vendor3GPP, 535}:  {name: "Min-Requested-Bandwidth-UL", typ: tU32},
	{Vendor3GPP, 536}:  {name: "Required-Access-Info", typ: tEnum, enum: map[uint32]string{0: "USER_LOCATION", 1: "MS_TIME_ZONE"}},
	{Vendor3GPP, 1016}: {name: "QoS-Information", typ: tGrouped},
	{Vendor3GPP, 1027}: {name: "IP-CAN-Type", typ: tEnum, enum: map[uint32]string{0: "3GPP-GPRS", 1: "DOCSIS", 2: "xDSL", 3: "WiMAX", 4: "3GPP2", 5: "3GPP-EPS", 6: "Non-3GPP-EPS", 7: "FBA", 8: "3GPP-5GS", 9: "Non-3GPP-5GS"}},
	{Vendor3GPP, 1028}: {name: "QoS-Class-Identifier", typ: tEnum},
	{Vendor3GPP, 1032}: {name: "RAT-Type", typ: tEnum, enum: map[uint32]string{0: "WLAN", 1: "VIRTUAL", 2: "TRUSTED-N3GA", 3: "TRUSTED-WLAN", 1000: "UTRAN", 1001: "GERAN", 1002: "GAN", 1003: "HSPA-EVOLUTION", 1004: "EUTRAN", 1005: "EUTRAN-NB-IoT", 1006: "NR", 1007: "LTE-M"}},
	{Vendor3GPP, 1503}: {name: "AN-Trusted", typ: tEnum, enum: map[uint32]string{0: "TRUSTED", 1: "UNTRUSTED"}},
	{Vendor3GPP, 1040}: {name: "APN-Aggregate-Max-Bitrate-DL", typ: tU32},
	{Vendor3GPP, 1041}: {name: "APN-Aggregate-Max-Bitrate-UL", typ: tU32},
	// Charging (TS 32.299)
	{Vendor3GPP, 823}:  {name: "Event-Type", typ: tGrouped},
	{Vendor3GPP, 824}:  {name: "SIP-Method", typ: tUTF8},
	{Vendor3GPP, 825}:  {name: "Event", typ: tUTF8},
	{Vendor3GPP, 829}:  {name: "Role-Of-Node", typ: tEnum, enum: map[uint32]string{0: "ORIGINATING_ROLE", 1: "TERMINATING_ROLE", 2: "FORWARDING_ROLE"}},
	{Vendor3GPP, 830}:  {name: "User-Session-Id", typ: tUTF8},
	{Vendor3GPP, 831}:  {name: "Calling-Party-Address", typ: tUTF8},
	{Vendor3GPP, 832}:  {name: "Called-Party-Address", typ: tUTF8},
	{Vendor3GPP, 833}:  {name: "Time-Stamps", typ: tGrouped},
	{Vendor3GPP, 834}:  {name: "SIP-Request-Timestamp", typ: tTime},
	{Vendor3GPP, 835}:  {name: "SIP-Response-Timestamp", typ: tTime},
	{Vendor3GPP, 836}:  {name: "Application-Server", typ: tUTF8},
	{Vendor3GPP, 837}:  {name: "Application-Provided-Called-Party-Address", typ: tUTF8},
	{Vendor3GPP, 838}:  {name: "Inter-Operator-Identifier", typ: tGrouped},
	{Vendor3GPP, 839}:  {name: "Originating-IOI", typ: tUTF8},
	{Vendor3GPP, 840}:  {name: "Terminating-IOI", typ: tUTF8},
	{Vendor3GPP, 841}:  {name: "IMS-Charging-Identifier", typ: tUTF8},
	{Vendor3GPP, 850}:  {name: "Application-Server-Information", typ: tGrouped},
	{Vendor3GPP, 851}:  {name: "Trunk-Group-ID", typ: tGrouped},
	{Vendor3GPP, 852}:  {name: "Incoming-Trunk-Group-ID", typ: tUTF8},
	{Vendor3GPP, 853}:  {name: "Outgoing-Trunk-Group-ID", typ: tUTF8},
	{Vendor3GPP, 855}:  {name: "Service-Id", typ: tUTF8},
	{Vendor3GPP, 861}:  {name: "Cause-Code", typ: tI32},
	{Vendor3GPP, 862}:  {name: "Node-Functionality", typ: tEnum, enum: map[uint32]string{0: "S-CSCF", 1: "P-CSCF", 2: "I-CSCF", 3: "MRFC", 4: "MGCF", 5: "BGCF", 6: "AS"}},
	{Vendor3GPP, 863}:  {name: "Service-Specific-Data", typ: tUTF8},
	{Vendor3GPP, 864}:  {name: "Originator", typ: tEnum, enum: map[uint32]string{0: "Calling Party", 1: "Called Party"}},
	{Vendor3GPP, 868}:  {name: "Time-Quota-Threshold", typ: tU32},
	{Vendor3GPP, 869}:  {name: "Volume-Quota-Threshold", typ: tU32},
	{Vendor3GPP, 870}:  {name: "Trigger-Type", typ: tEnum},
	{Vendor3GPP, 871}:  {name: "Quota-Holding-Time", typ: tU32},
	{Vendor3GPP, 872}:  {name: "Reporting-Reason", typ: tEnum, enum: map[uint32]string{0: "THRESHOLD", 1: "QHT", 2: "FINAL", 3: "QUOTA_EXHAUSTED", 4: "VALIDITY_TIME", 5: "OTHER_QUOTA_TYPE", 6: "RATING_CONDITION_CHANGE", 7: "FORCED_REAUTHORISATION", 8: "POOL_EXHAUSTED", 9: "UNUSED_QUOTA_TIMER"}},
	{Vendor3GPP, 873}:  {name: "Service-Information", typ: tGrouped},
	{Vendor3GPP, 874}:  {name: "PS-Information", typ: tGrouped},
	{Vendor3GPP, 876}:  {name: "IMS-Information", typ: tGrouped},
	{Vendor3GPP, 886}:  {name: "Originator-Address", typ: tGrouped},
	{Vendor3GPP, 888}:  {name: "Expires", typ: tU32},
	{Vendor3GPP, 897}:  {name: "Address-Data", typ: tUTF8},
	{Vendor3GPP, 898}:  {name: "Address-Domain", typ: tGrouped},
	{Vendor3GPP, 899}:  {name: "Address-Type", typ: tEnum, enum: map[uint32]string{0: "e-mail address", 1: "MSISDN", 2: "IPv4 Address", 3: "IPv6 Address", 4: "Numeric Shortcode", 5: "Alphanumeric Shortcode", 6: "Other", 7: "IMSI"}},
	{Vendor3GPP, 1200}: {name: "Domain-Name", typ: tUTF8},
	{Vendor3GPP, 1201}: {name: "Recipient-Address", typ: tGrouped},
	{Vendor3GPP, 1202}: {name: "Submission-Time", typ: tTime},
	{Vendor3GPP, 1208}: {name: "Addressee-Type", typ: tEnum, enum: map[uint32]string{0: "TO", 1: "CC", 2: "BCC"}},
	{Vendor3GPP, 1226}: {name: "Unit-Quota-Threshold", typ: tU32},
	{Vendor3GPP, 1249}: {name: "Service-Specific-Info", typ: tGrouped},
	{Vendor3GPP, 1250}: {name: "Called-Asserted-Identity", typ: tUTF8},
	{Vendor3GPP, 1251}: {name: "Requested-Party-Address", typ: tUTF8},
	{Vendor3GPP, 1257}: {name: "Service-Specific-Type", typ: tU32},
	{Vendor3GPP, 1263}: {name: "Access-Network-Information", typ: tOctets},
	{Vendor3GPP, 1264}: {name: "Trigger", typ: tGrouped},
	{Vendor3GPP, 2000}: {name: "SMS-Information", typ: tGrouped},
	{Vendor3GPP, 2001}: {name: "Data-Coding-Scheme", typ: tI32},
	{Vendor3GPP, 2002}: {name: "Destination-Interface", typ: tGrouped},
	{Vendor3GPP, 2003}: {name: "Interface-Id", typ: tUTF8},
	{Vendor3GPP, 2004}: {name: "Interface-Port", typ: tUTF8},
	{Vendor3GPP, 2005}: {name: "Interface-Text", typ: tUTF8},
	{Vendor3GPP, 2006}: {name: "Interface-Type", typ: tEnum, enum: map[uint32]string{0: "Unknown", 1: "MOBILE_ORIGINATING", 2: "MOBILE_TERMINATING", 3: "APPLICATION_ORIGINATING", 4: "APPLICATION_TERMINATION"}},
	{Vendor3GPP, 2007}: {name: "SM-Message-Type", typ: tEnum, enum: map[uint32]string{0: "SUBMISSION", 1: "DELIVERY_REPORT", 2: "SM Service Request", 3: "T4 Device Trigger", 4: "SM Device Trigger", 5: "MO-SMS T4 submission"}},
	{Vendor3GPP, 2008}: {name: "Originator-SCCP-Address", typ: tAddr},
	{Vendor3GPP, 2009}: {name: "Originator-Interface", typ: tGrouped},
	{Vendor3GPP, 2010}: {name: "Recipient-SCCP-Address", typ: tAddr},
	{Vendor3GPP, 2011}: {name: "Reply-Path-Requested", typ: tEnum, enum: map[uint32]string{0: "No Reply Path Set", 1: "Reply path Set"}},
	{Vendor3GPP, 2012}: {name: "SM-Discharge-Time", typ: tTime},
	{Vendor3GPP, 2013}: {name: "SM-Protocol-ID", typ: tOctets},
	{Vendor3GPP, 2014}: {name: "SM-Status", typ: tOctets},
	{Vendor3GPP, 2015}: {name: "SM-User-Data-Header", typ: tOctets},
	{Vendor3GPP, 2016}: {name: "SMS-Node", typ: tEnum, enum: map[uint32]string{0: "SMS Router", 1: "IP-SM-GW", 2: "SMS Router and IP-SM-GW", 3: "SMS-SC"}},
	{Vendor3GPP, 2017}: {name: "SMSC-Address", typ: tAddr},
	{Vendor3GPP, 2018}: {name: "Client-Address", typ: tAddr},
	{Vendor3GPP, 2019}: {name: "Number-Of-Messages-Sent", typ: tU32},
	{Vendor3GPP, 2026}: {name: "Recipient-Info", typ: tGrouped},
	{Vendor3GPP, 2027}: {name: "Originator-Received-Address", typ: tGrouped},
	{Vendor3GPP, 2028}: {name: "Recipient-Received-Address", typ: tGrouped},
	{Vendor3GPP, 2029}: {name: "SM-Service-Type", typ: tEnum},
	{Vendor3GPP, 2301}: {name: "SIP-Request-Timestamp-Fraction", typ: tU32},
	{Vendor3GPP, 2302}: {name: "SIP-Response-Timestamp-Fraction", typ: tU32},
	{Vendor3GPP, 2702}: {name: "Status-AS-Code", typ: tEnum, enum: map[uint32]string{0: "4xx", 1: "5xx", 2: "Timeout"}},
	{Vendor3GPP, 3408}: {name: "SM-Sequence-Number", typ: tU32},
	{Vendor3GPP, 3409}: {name: "SMS-Result", typ: tU32},
	// S6a/S6d vectors (TS 29.272): never shown either.
	{Vendor3GPP, 1413}: {name: "Authentication-Info", typ: tGrouped},
	{Vendor3GPP, 1414}: {name: "E-UTRAN-Vector", typ: tGrouped},
	{Vendor3GPP, 1415}: {name: "UTRAN-Vector", typ: tGrouped},
	{Vendor3GPP, 1416}: {name: "GERAN-Vector", typ: tGrouped},
	{Vendor3GPP, 1447}: {name: "RAND", typ: tOctets, secret: true},
	{Vendor3GPP, 1448}: {name: "XRES", typ: tOctets, secret: true},
	{Vendor3GPP, 1449}: {name: "AUTN", typ: tOctets, secret: true},
	{Vendor3GPP, 1450}: {name: "KASME", typ: tOctets, secret: true},
	{Vendor3GPP, 1453}: {name: "Kc", typ: tOctets, secret: true},
	{Vendor3GPP, 1454}: {name: "SRES", typ: tOctets, secret: true},
}

type cmdDef struct{ req, ans, long string }

// commands by code. Codes 300-309 are Cx and Sh; the names don't clash.
var cmdDict = map[uint32]cmdDef{
	257: {"CER", "CEA", "Capabilities-Exchange"},
	258: {"RAR", "RAA", "Re-Auth"},
	265: {"AAR", "AAA", "AA"},
	271: {"ACR", "ACA", "Accounting"},
	272: {"CCR", "CCA", "Credit-Control"},
	274: {"ASR", "ASA", "Abort-Session"},
	275: {"STR", "STA", "Session-Termination"},
	280: {"DWR", "DWA", "Device-Watchdog"},
	282: {"DPR", "DPA", "Disconnect-Peer"},
	300: {"UAR", "UAA", "User-Authorization"},
	301: {"SAR", "SAA", "Server-Assignment"},
	302: {"LIR", "LIA", "Location-Info"},
	303: {"MAR", "MAA", "Multimedia-Auth"},
	304: {"RTR", "RTA", "Registration-Termination"},
	305: {"PPR", "PPA", "Push-Profile"},
	306: {"UDR", "UDA", "User-Data"},
	307: {"PUR", "PUA", "Profile-Update"},
	308: {"SNR", "SNA", "Subscribe-Notifications"},
	309: {"PNR", "PNA", "Push-Notification"},
	316: {"ULR", "ULA", "Update-Location"},
	317: {"CLR", "CLA", "Cancel-Location"},
	318: {"AIR", "AIA", "Authentication-Information"},
	319: {"IDR", "IDA", "Insert-Subscriber-Data"},
	320: {"DSR", "DSA", "Delete-Subscriber-Data"},
	321: {"PUER", "PUEA", "Purge-UE"},
	322: {"RSR", "RSA", "Reset"},
	323: {"NOR", "NOA", "Notify"},
}

// AppName names a Diameter application id.
func AppName(id uint32) string {
	switch id {
	case 0:
		return "Base"
	case 3:
		return "Accounting"
	case 4:
		return "Ro"
	case 16777216:
		return "Cx"
	case 16777217:
		return "Sh"
	case 16777236:
		return "Rx"
	case 16777238:
		return "Gx"
	case 16777251:
		return "S6a"
	case 16777252:
		return "S13"
	case 16777312:
		return "S6c"
	case 16777291:
		return "SLh"
	}
	return ""
}

// ResultCodeName names a base Result-Code.
func ResultCodeName(code uint32) string {
	if n, ok := resultNames[code]; ok {
		return n
	}
	return ""
}

// ExperimentalResultName names a 3GPP Experimental-Result-Code.
func ExperimentalResultName(code uint32) string {
	if n, ok := expResultNames[code]; ok {
		return n
	}
	return ""
}

var resultNames = map[uint32]string{
	1001: "DIAMETER_MULTI_ROUND_AUTH",
	2001: "DIAMETER_SUCCESS", 2002: "DIAMETER_LIMITED_SUCCESS",
	3001: "DIAMETER_COMMAND_UNSUPPORTED", 3002: "DIAMETER_UNABLE_TO_DELIVER", 3003: "DIAMETER_REALM_NOT_SERVED",
	3004: "DIAMETER_TOO_BUSY", 3005: "DIAMETER_LOOP_DETECTED", 3006: "DIAMETER_REDIRECT_INDICATION",
	3007: "DIAMETER_APPLICATION_UNSUPPORTED", 3008: "DIAMETER_INVALID_HDR_BITS", 3009: "DIAMETER_INVALID_AVP_BITS",
	3010: "DIAMETER_UNKNOWN_PEER",
	4001: "DIAMETER_AUTHENTICATION_REJECTED", 4002: "DIAMETER_OUT_OF_SPACE", 4003: "ELECTION_LOST",
	4010: "DIAMETER_END_USER_SERVICE_DENIED", 4011: "DIAMETER_CREDIT_CONTROL_NOT_APPLICABLE", 4012: "DIAMETER_CREDIT_LIMIT_REACHED",
	5001: "DIAMETER_AVP_UNSUPPORTED", 5002: "DIAMETER_UNKNOWN_SESSION_ID", 5003: "DIAMETER_AUTHORIZATION_REJECTED",
	5004: "DIAMETER_INVALID_AVP_VALUE", 5005: "DIAMETER_MISSING_AVP", 5006: "DIAMETER_RESOURCES_EXCEEDED",
	5007: "DIAMETER_CONTRADICTING_AVPS", 5008: "DIAMETER_AVP_NOT_ALLOWED", 5009: "DIAMETER_AVP_OCCURS_TOO_MANY_TIMES",
	5010: "DIAMETER_NO_COMMON_APPLICATION", 5011: "DIAMETER_UNSUPPORTED_VERSION", 5012: "DIAMETER_UNABLE_TO_COMPLY",
	5013: "DIAMETER_INVALID_BIT_IN_HEADER", 5014: "DIAMETER_INVALID_AVP_LENGTH", 5015: "DIAMETER_INVALID_MESSAGE_LENGTH",
	5016: "DIAMETER_INVALID_AVP_BIT_COMBO", 5017: "DIAMETER_NO_COMMON_SECURITY", 5030: "DIAMETER_USER_UNKNOWN",
	5031: "DIAMETER_RATING_FAILED",
}

var expResultNames = map[uint32]string{
	2001: "DIAMETER_FIRST_REGISTRATION", 2002: "DIAMETER_SUBSEQUENT_REGISTRATION", 2003: "DIAMETER_UNREGISTERED_SERVICE",
	2004: "DIAMETER_SUCCESS_SERVER_NAME_NOT_STORED", 2021: "DIAMETER_PDP_CONTEXT_DELETION_INDICATION",
	4100: "DIAMETER_USER_DATA_NOT_AVAILABLE", 4101: "DIAMETER_PRIOR_UPDATE_IN_PROGRESS",
	4181: "DIAMETER_AUTHENTICATION_DATA_UNAVAILABLE",
	5001: "DIAMETER_ERROR_USER_UNKNOWN", 5002: "DIAMETER_ERROR_IDENTITIES_DONT_MATCH",
	5003: "DIAMETER_ERROR_IDENTITY_NOT_REGISTERED", 5004: "DIAMETER_ERROR_ROAMING_NOT_ALLOWED",
	5005: "DIAMETER_ERROR_IDENTITY_ALREADY_REGISTERED", 5006: "DIAMETER_ERROR_AUTH_SCHEME_NOT_SUPPORTED",
	5007: "DIAMETER_ERROR_IN_ASSIGNMENT_TYPE", 5008: "DIAMETER_ERROR_TOO_MUCH_DATA",
	5009: "DIAMETER_ERROR_NOT_SUPPORTED_USER_DATA", 5011: "DIAMETER_ERROR_FEATURE_UNSUPPORTED",
	5012: "DIAMETER_ERROR_SERVING_NODE_FEATURE_UNSUPPORTED",
	5061: "INVALID_SERVICE_INFORMATION", 5062: "FILTER_RESTRICTIONS", 5063: "REQUESTED_SERVICE_NOT_AUTHORIZED",
	5064: "DUPLICATED_AF_SESSION", 5065: "IP-CAN_SESSION_NOT_AVAILABLE", 5066: "UNAUTHORIZED_NON_EMERGENCY_SESSION",
	5067: "UNAUTHORIZED_SPONSORED_DATA_CONNECTIVITY", 5068: "TEMPORARY_NETWORK_FAILURE",
	5100: "DIAMETER_ERROR_USER_DATA_NOT_RECOGNIZED", 5101: "DIAMETER_ERROR_OPERATION_NOT_ALLOWED",
	5102: "DIAMETER_ERROR_USER_DATA_CANNOT_BE_READ", 5103: "DIAMETER_ERROR_USER_DATA_CANNOT_BE_MODIFIED",
	5104: "DIAMETER_ERROR_USER_DATA_CANNOT_BE_NOTIFIED", 5105: "DIAMETER_ERROR_TRANSPARENT_DATA_OUT_OF_SYNC",
	5106: "DIAMETER_ERROR_SUBS_DATA_ABSENT", 5107: "DIAMETER_ERROR_NO_SUBSCRIPTION_TO_DATA",
	5108: "DIAMETER_ERROR_DSAI_NOT_AVAILABLE",
	5420: "DIAMETER_ERROR_UNKNOWN_EPS_SUBSCRIPTION", 5421: "DIAMETER_ERROR_RAT_NOT_ALLOWED",
}
