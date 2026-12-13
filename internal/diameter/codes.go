package diameter

import "fmt"

// Application identifiers.
const (
	AppBase          uint32 = 0          // common messages (CER, DWR, DPR)
	AppCreditControl uint32 = 4          // RFC 4006 (Ro, Gy)
	AppRelay         uint32 = 0xffffffff // relay agents advertise this
)

// Command codes.
const (
	CmdCapabilitiesExchange uint32 = 257 // CER/CEA
	CmdReAuth               uint32 = 258 // RAR/RAA
	CmdCreditControl        uint32 = 272 // CCR/CCA
	CmdAbortSession         uint32 = 274 // ASR/ASA
	CmdSessionTermination   uint32 = 275 // STR/STA
	CmdDeviceWatchdog       uint32 = 280 // DWR/DWA
	CmdDisconnectPeer       uint32 = 282 // DPR/DPA
)

// Base protocol AVP codes (RFC 6733).
const (
	CodeUserName                    uint32 = 1
	CodeAcctInterimInterval         uint32 = 85
	CodeEventTimestamp              uint32 = 55
	CodeHostIPAddress               uint32 = 257
	CodeAuthApplicationID           uint32 = 258
	CodeAcctApplicationID           uint32 = 259
	CodeVendorSpecificApplicationID uint32 = 260
	CodeRedirectHostUsage           uint32 = 261
	CodeRedirectMaxCacheTime        uint32 = 262
	CodeSessionID                   uint32 = 263
	CodeOriginHost                  uint32 = 264
	CodeSupportedVendorID           uint32 = 265
	CodeVendorID                    uint32 = 266
	CodeFirmwareRevision            uint32 = 267
	CodeResultCode                  uint32 = 268
	CodeProductName                 uint32 = 269
	CodeDisconnectCause             uint32 = 273
	CodeAuthRequestType             uint32 = 274
	CodeAuthGracePeriod             uint32 = 276
	CodeAuthSessionState            uint32 = 277
	CodeOriginStateID               uint32 = 278
	CodeFailedAVP                   uint32 = 279
	CodeProxyHost                   uint32 = 280
	CodeErrorMessage                uint32 = 281
	CodeRouteRecord                 uint32 = 282
	CodeDestinationRealm            uint32 = 283
	CodeProxyInfo                   uint32 = 284
	CodeReAuthRequestType           uint32 = 285
	CodeAuthorizationLifetime       uint32 = 291
	CodeRedirectHost                uint32 = 292
	CodeDestinationHost             uint32 = 293
	CodeErrorReportingHost          uint32 = 294
	CodeTerminationCause            uint32 = 295
	CodeOriginRealm                 uint32 = 296
	CodeExperimentalResult          uint32 = 297
	CodeExperimentalResultCode      uint32 = 298
	CodeInbandSecurityID            uint32 = 299
	CodeAccountingRecordType        uint32 = 480
	CodeAccountingRecordNumber      uint32 = 485
)

// Credit-control AVP codes (RFC 4006 / RFC 8506).
const (
	CodeCCCorrelationID               uint32 = 411
	CodeCCInputOctets                 uint32 = 412
	CodeCCMoney                       uint32 = 413
	CodeCCOutputOctets                uint32 = 414
	CodeCCRequestNumber               uint32 = 415
	CodeCCRequestType                 uint32 = 416
	CodeCCServiceSpecificUnits        uint32 = 417
	CodeCCSessionFailover             uint32 = 418
	CodeCCSubSessionID                uint32 = 419
	CodeCCTime                        uint32 = 420
	CodeCCTotalOctets                 uint32 = 421
	CodeCheckBalanceResult            uint32 = 422
	CodeCostInformation               uint32 = 423
	CodeCostUnit                      uint32 = 424
	CodeCurrencyCode                  uint32 = 425
	CodeCreditControl                 uint32 = 426
	CodeCreditControlFailureHandling  uint32 = 427
	CodeDirectDebitingFailureHandling uint32 = 428
	CodeExponent                      uint32 = 429
	CodeFinalUnitIndication           uint32 = 430
	CodeGrantedServiceUnit            uint32 = 431
	CodeRatingGroup                   uint32 = 432
	CodeRedirectAddressType           uint32 = 433
	CodeRedirectServer                uint32 = 434
	CodeRedirectServerAddress         uint32 = 435
	CodeRequestedAction               uint32 = 436
	CodeRequestedServiceUnit          uint32 = 437
	CodeRestrictionFilterRule         uint32 = 438
	CodeServiceIdentifier             uint32 = 439
	CodeServiceParameterInfo          uint32 = 440
	CodeSubscriptionID                uint32 = 443
	CodeSubscriptionIDData            uint32 = 444
	CodeUnitValue                     uint32 = 445
	CodeUsedServiceUnit               uint32 = 446
	CodeValueDigits                   uint32 = 447
	CodeValidityTime                  uint32 = 448
	CodeFinalUnitAction               uint32 = 449
	CodeSubscriptionIDType            uint32 = 450
	CodeTariffTimeChange              uint32 = 451
	CodeTariffChangeUsage             uint32 = 452
	CodeGSUPoolIdentifier             uint32 = 453
	CodeCCUnitType                    uint32 = 454
	CodeMultipleServicesIndicator     uint32 = 455
	CodeMultipleServicesCreditCtrl    uint32 = 456
	CodeGSUPoolReference              uint32 = 457
	CodeUserEquipmentInfo             uint32 = 458
	CodeUserEquipmentInfoType         uint32 = 459
	CodeUserEquipmentInfoValue        uint32 = 460
	CodeServiceContextID              uint32 = 461
)

// 3GPP charging AVP codes (TS 32.299, vendor 10415).
const (
	Code3GPPIMSIMCCMNC                 uint32 = 8
	CodeEventType                      uint32 = 823
	CodeSIPMethod                      uint32 = 824
	CodeEvent                          uint32 = 825
	CodeRoleOfNode                     uint32 = 829
	CodeUserSessionID                  uint32 = 830
	CodeCallingPartyAddress            uint32 = 831
	CodeCalledPartyAddress             uint32 = 832
	CodeTimeStamps                     uint32 = 833
	CodeSIPRequestTimestamp            uint32 = 834
	CodeSIPResponseTimestamp           uint32 = 835
	CodeApplicationServer              uint32 = 836
	CodeApplicationProvidedCalledParty uint32 = 837
	CodeInterOperatorIdentifier        uint32 = 838
	CodeOriginatingIOI                 uint32 = 839
	CodeTerminatingIOI                 uint32 = 840
	CodeIMSChargingIdentifier          uint32 = 841
	CodeApplicationServerInformation   uint32 = 850
	CodeTrunkGroupID                   uint32 = 851
	CodeIncomingTrunkGroupID           uint32 = 852
	CodeOutgoingTrunkGroupID           uint32 = 853
	CodeServiceID                      uint32 = 855
	CodeCauseCode                      uint32 = 861
	CodeNodeFunctionality              uint32 = 862
	CodeOriginator                     uint32 = 864
	CodeTimeQuotaThreshold             uint32 = 868
	CodeVolumeQuotaThreshold           uint32 = 869
	CodeTriggerType                    uint32 = 870
	CodeQuotaHoldingTime               uint32 = 871
	CodeReportingReason                uint32 = 872
	CodeServiceInformation             uint32 = 873
	CodeIMSInformation                 uint32 = 876
	CodeOriginatorAddress              uint32 = 886
	CodeExpires                        uint32 = 888
	CodeAddressData                    uint32 = 897
	CodeAddressDomain                  uint32 = 898
	CodeAddressType                    uint32 = 899
	CodeDomainName                     uint32 = 1200
	CodeRecipientAddress               uint32 = 1201
	CodeSubmissionTime                 uint32 = 1202
	CodeAddresseeType                  uint32 = 1208
	CodeMessageSize                    uint32 = 1212
	CodeMessageClass                   uint32 = 1213
	CodeClassIdentifier                uint32 = 1214
	CodeUnitQuotaThreshold             uint32 = 1226
	CodeCalledAssertedIdentity         uint32 = 1250
	CodeRequestedPartyAddress          uint32 = 1251
	CodeAccessNetworkInformation       uint32 = 1263
	CodeTrigger                        uint32 = 1264
	CodeSMSInformation                 uint32 = 2000
	CodeDataCodingScheme               uint32 = 2001
	CodeDestinationInterface           uint32 = 2002
	CodeInterfaceID                    uint32 = 2003
	CodeInterfacePort                  uint32 = 2004
	CodeInterfaceText                  uint32 = 2005
	CodeInterfaceType                  uint32 = 2006
	CodeSMMessageType                  uint32 = 2007
	CodeOriginatorSCCPAddress          uint32 = 2008
	CodeOriginatorInterface            uint32 = 2009
	CodeRecipientSCCPAddress           uint32 = 2010
	CodeReplyPathRequested             uint32 = 2011
	CodeSMDischargeTime                uint32 = 2012
	CodeSMProtocolID                   uint32 = 2013
	CodeSMStatus                       uint32 = 2014
	CodeSMUserDataHeader               uint32 = 2015
	CodeSMSNode                        uint32 = 2016
	CodeSMSCAddress                    uint32 = 2017
	CodeClientAddress                  uint32 = 2018
	CodeNumberOfMessagesSent           uint32 = 2019
	CodeRecipientInfo                  uint32 = 2026
	CodeOriginatorReceivedAddress      uint32 = 2027
	CodeRecipientReceivedAddress       uint32 = 2028
	CodeSMServiceType                  uint32 = 2029
	CodeSIPRequestTimestampFraction    uint32 = 2301
	CodeSIPResponseTimestampFraction   uint32 = 2302
	CodeSMSequenceNumber               uint32 = 3408
)

// CC-Request-Type values (RFC 4006 §8.3).
const (
	CCInitial     uint32 = 1
	CCUpdate      uint32 = 2
	CCTermination uint32 = 3
	CCEvent       uint32 = 4
)

// Subscription-Id-Type values (RFC 4006 §8.47).
const (
	SubscriptionE164    uint32 = 0
	SubscriptionIMSI    uint32 = 1
	SubscriptionSIPURI  uint32 = 2
	SubscriptionNAI     uint32 = 3
	SubscriptionPrivate uint32 = 4
)

// Requested-Action values (RFC 4006 §8.41).
const (
	ActionDirectDebiting uint32 = 0
	ActionRefundAccount  uint32 = 1
	ActionCheckBalance   uint32 = 2
	ActionPriceEnquiry   uint32 = 3
)

// Final-Unit-Action values (RFC 4006 §8.35).
const (
	FinalUnitTerminate      uint32 = 0
	FinalUnitRedirect       uint32 = 1
	FinalUnitRestrictAccess uint32 = 2
)

// Disconnect-Cause values (RFC 6733 §5.4.3).
const (
	DisconnectRebooting            uint32 = 0
	DisconnectBusy                 uint32 = 1
	DisconnectDoNotWantToTalkToYou uint32 = 2
)

// Result codes (RFC 6733 §7.1, RFC 4006 §9).
const (
	ResultSuccess                    uint32 = 2001
	ResultLimitedSuccess             uint32 = 2002
	ResultCommandUnsupported         uint32 = 3001
	ResultUnableToDeliver            uint32 = 3002
	ResultRealmNotServed             uint32 = 3003
	ResultTooBusy                    uint32 = 3004
	ResultLoopDetected               uint32 = 3005
	ResultRedirectIndication         uint32 = 3006
	ResultApplicationUnsupported     uint32 = 3007
	ResultInvalidHdrBits             uint32 = 3008
	ResultInvalidAVPBits             uint32 = 3009
	ResultUnknownPeer                uint32 = 3010
	ResultAuthenticationRejected     uint32 = 4001
	ResultOutOfSpace                 uint32 = 4002
	ResultElectionLost               uint32 = 4003
	ResultEndUserServiceDenied       uint32 = 4010
	ResultCreditControlNotApplicable uint32 = 4011
	ResultCreditLimitReached         uint32 = 4012
	ResultAVPUnsupported             uint32 = 5001
	ResultUnknownSessionID           uint32 = 5002
	ResultAuthorizationRejected      uint32 = 5003
	ResultInvalidAVPValue            uint32 = 5004
	ResultMissingAVP                 uint32 = 5005
	ResultResourcesExceeded          uint32 = 5006
	ResultContradictingAVPs          uint32 = 5007
	ResultAVPNotAllowed              uint32 = 5008
	ResultAVPOccursTooManyTimes      uint32 = 5009
	ResultNoCommonApplication        uint32 = 5010
	ResultUnsupportedVersion         uint32 = 5011
	ResultUnableToComply             uint32 = 5012
	ResultInvalidBitInHeader         uint32 = 5013
	ResultInvalidAVPLength           uint32 = 5014
	ResultInvalidMessageLength       uint32 = 5015
	ResultInvalidAVPBitCombo         uint32 = 5016
	ResultNoCommonSecurity           uint32 = 5017
	ResultUserUnknown                uint32 = 5030
	ResultRatingFailed               uint32 = 5031
)

// IsProtocolError reports whether a result code is a protocol error
// (3xxx), which RFC 6733 §7.1.3 sends with the E bit set.
func IsProtocolError(code uint32) bool { return code >= 3000 && code < 4000 }

var resultNames = map[uint32]string{
	2001: "DIAMETER_SUCCESS", 2002: "DIAMETER_LIMITED_SUCCESS",
	3001: "DIAMETER_COMMAND_UNSUPPORTED", 3002: "DIAMETER_UNABLE_TO_DELIVER",
	3003: "DIAMETER_REALM_NOT_SERVED", 3004: "DIAMETER_TOO_BUSY",
	3005: "DIAMETER_LOOP_DETECTED", 3006: "DIAMETER_REDIRECT_INDICATION",
	3007: "DIAMETER_APPLICATION_UNSUPPORTED", 3008: "DIAMETER_INVALID_HDR_BITS",
	3009: "DIAMETER_INVALID_AVP_BITS", 3010: "DIAMETER_UNKNOWN_PEER",
	4001: "DIAMETER_AUTHENTICATION_REJECTED", 4002: "DIAMETER_OUT_OF_SPACE",
	4003: "ELECTION_LOST", 4010: "DIAMETER_END_USER_SERVICE_DENIED",
	4011: "DIAMETER_CREDIT_CONTROL_NOT_APPLICABLE", 4012: "DIAMETER_CREDIT_LIMIT_REACHED",
	5001: "DIAMETER_AVP_UNSUPPORTED", 5002: "DIAMETER_UNKNOWN_SESSION_ID",
	5003: "DIAMETER_AUTHORIZATION_REJECTED", 5004: "DIAMETER_INVALID_AVP_VALUE",
	5005: "DIAMETER_MISSING_AVP", 5006: "DIAMETER_RESOURCES_EXCEEDED",
	5007: "DIAMETER_CONTRADICTING_AVPS", 5008: "DIAMETER_AVP_NOT_ALLOWED",
	5009: "DIAMETER_AVP_OCCURS_TOO_MANY_TIMES", 5010: "DIAMETER_NO_COMMON_APPLICATION",
	5011: "DIAMETER_UNSUPPORTED_VERSION", 5012: "DIAMETER_UNABLE_TO_COMPLY",
	5013: "DIAMETER_INVALID_BIT_IN_HEADER", 5014: "DIAMETER_INVALID_AVP_LENGTH",
	5015: "DIAMETER_INVALID_MESSAGE_LENGTH", 5016: "DIAMETER_INVALID_AVP_BIT_COMBO",
	5017: "DIAMETER_NO_COMMON_SECURITY", 5030: "DIAMETER_USER_UNKNOWN",
	5031: "DIAMETER_RATING_FAILED",
}

// ResultName is the RFC name of a result code ("DIAMETER_SUCCESS"), or the
// number when it is not in the table.
func ResultName(code uint32) string {
	if n, ok := resultNames[code]; ok {
		return n
	}
	return fmt.Sprint(code)
}

var commandNames = map[uint32][2]string{
	CmdCapabilitiesExchange: {"CER", "CEA"},
	CmdReAuth:               {"RAR", "RAA"},
	CmdCreditControl:        {"CCR", "CCA"},
	CmdAbortSession:         {"ASR", "ASA"},
	CmdSessionTermination:   {"STR", "STA"},
	CmdDeviceWatchdog:       {"DWR", "DWA"},
	CmdDisconnectPeer:       {"DPR", "DPA"},
}

// CommandName is the short name of a command ("CCR", "CEA"), or the code.
func CommandName(code uint32, request bool) string {
	if n, ok := commandNames[code]; ok {
		if request {
			return n[0]
		}
		return n[1]
	}
	if request {
		return fmt.Sprintf("REQ(%d)", code)
	}
	return fmt.Sprintf("ANS(%d)", code)
}

type avpKey struct{ code, vendor uint32 }

var avpNames = map[avpKey]string{
	{CodeUserName, 0}: "User-Name", {CodeAcctInterimInterval, 0}: "Acct-Interim-Interval",
	{CodeEventTimestamp, 0}: "Event-Timestamp", {CodeHostIPAddress, 0}: "Host-IP-Address",
	{CodeAuthApplicationID, 0}: "Auth-Application-Id", {CodeAcctApplicationID, 0}: "Acct-Application-Id",
	{CodeVendorSpecificApplicationID, 0}: "Vendor-Specific-Application-Id",
	{CodeSessionID, 0}:                   "Session-Id", {CodeOriginHost, 0}: "Origin-Host",
	{CodeSupportedVendorID, 0}: "Supported-Vendor-Id", {CodeVendorID, 0}: "Vendor-Id",
	{CodeFirmwareRevision, 0}: "Firmware-Revision", {CodeResultCode, 0}: "Result-Code",
	{CodeProductName, 0}: "Product-Name", {CodeDisconnectCause, 0}: "Disconnect-Cause",
	{CodeAuthSessionState, 0}: "Auth-Session-State", {CodeOriginStateID, 0}: "Origin-State-Id",
	{CodeFailedAVP, 0}: "Failed-AVP", {CodeErrorMessage, 0}: "Error-Message",
	{CodeRouteRecord, 0}: "Route-Record", {CodeDestinationRealm, 0}: "Destination-Realm",
	{CodeProxyInfo, 0}: "Proxy-Info", {CodeReAuthRequestType, 0}: "Re-Auth-Request-Type",
	{CodeDestinationHost, 0}: "Destination-Host", {CodeErrorReportingHost, 0}: "Error-Reporting-Host",
	{CodeTerminationCause, 0}: "Termination-Cause", {CodeOriginRealm, 0}: "Origin-Realm",
	{CodeExperimentalResult, 0}: "Experimental-Result", {CodeExperimentalResultCode, 0}: "Experimental-Result-Code",
	{CodeInbandSecurityID, 0}: "Inband-Security-Id", {CodeAccountingRecordType, 0}: "Accounting-Record-Type",
	{CodeAccountingRecordNumber, 0}: "Accounting-Record-Number",
	{CodeCCInputOctets, 0}:          "CC-Input-Octets", {CodeCCOutputOctets, 0}: "CC-Output-Octets",
	{CodeCCRequestNumber, 0}: "CC-Request-Number", {CodeCCRequestType, 0}: "CC-Request-Type",
	{CodeCCServiceSpecificUnits, 0}: "CC-Service-Specific-Units", {CodeCCSessionFailover, 0}: "CC-Session-Failover",
	{CodeCCTime, 0}: "CC-Time", {CodeCCTotalOctets, 0}: "CC-Total-Octets",
	{CodeCreditControlFailureHandling, 0}: "Credit-Control-Failure-Handling",
	{CodeFinalUnitIndication, 0}:          "Final-Unit-Indication", {CodeGrantedServiceUnit, 0}: "Granted-Service-Unit",
	{CodeRatingGroup, 0}: "Rating-Group", {CodeRedirectAddressType, 0}: "Redirect-Address-Type",
	{CodeRedirectServer, 0}: "Redirect-Server", {CodeRedirectServerAddress, 0}: "Redirect-Server-Address",
	{CodeRequestedAction, 0}: "Requested-Action", {CodeRequestedServiceUnit, 0}: "Requested-Service-Unit",
	{CodeServiceIdentifier, 0}: "Service-Identifier", {CodeSubscriptionID, 0}: "Subscription-Id",
	{CodeSubscriptionIDData, 0}: "Subscription-Id-Data", {CodeUsedServiceUnit, 0}: "Used-Service-Unit",
	{CodeValidityTime, 0}: "Validity-Time", {CodeFinalUnitAction, 0}: "Final-Unit-Action",
	{CodeSubscriptionIDType, 0}: "Subscription-Id-Type", {CodeMultipleServicesIndicator, 0}: "Multiple-Services-Indicator",
	{CodeMultipleServicesCreditCtrl, 0}: "Multiple-Services-Credit-Control",
	{CodeUserEquipmentInfo, 0}:          "User-Equipment-Info", {CodeUserEquipmentInfoType, 0}: "User-Equipment-Info-Type",
	{CodeUserEquipmentInfoValue, 0}: "User-Equipment-Info-Value", {CodeServiceContextID, 0}: "Service-Context-Id",
	{Code3GPPIMSIMCCMNC, Vendor3GPP}: "3GPP-IMSI-MCC-MNC",
	{CodeEventType, Vendor3GPP}:      "Event-Type", {CodeSIPMethod, Vendor3GPP}: "SIP-Method",
	{CodeEvent, Vendor3GPP}: "Event", {CodeRoleOfNode, Vendor3GPP}: "Role-Of-Node",
	{CodeUserSessionID, Vendor3GPP}: "User-Session-Id", {CodeCallingPartyAddress, Vendor3GPP}: "Calling-Party-Address",
	{CodeCalledPartyAddress, Vendor3GPP}: "Called-Party-Address", {CodeTimeStamps, Vendor3GPP}: "Time-Stamps",
	{CodeSIPRequestTimestamp, Vendor3GPP}: "SIP-Request-Timestamp", {CodeSIPResponseTimestamp, Vendor3GPP}: "SIP-Response-Timestamp",
	{CodeApplicationServer, Vendor3GPP}:              "Application-Server",
	{CodeApplicationProvidedCalledParty, Vendor3GPP}: "Application-Provided-Called-Party-Address",
	{CodeInterOperatorIdentifier, Vendor3GPP}:        "Inter-Operator-Identifier", {CodeOriginatingIOI, Vendor3GPP}: "Originating-IOI",
	{CodeTerminatingIOI, Vendor3GPP}: "Terminating-IOI", {CodeIMSChargingIdentifier, Vendor3GPP}: "IMS-Charging-Identifier",
	{CodeApplicationServerInformation, Vendor3GPP}: "Application-Server-Information",
	{CodeTrunkGroupID, Vendor3GPP}:                 "Trunk-Group-Id", {CodeIncomingTrunkGroupID, Vendor3GPP}: "Incoming-Trunk-Group-Id",
	{CodeOutgoingTrunkGroupID, Vendor3GPP}: "Outgoing-Trunk-Group-Id", {CodeServiceID, Vendor3GPP}: "Service-ID",
	{CodeCauseCode, Vendor3GPP}: "Cause-Code", {CodeNodeFunctionality, Vendor3GPP}: "Node-Functionality",
	{CodeTimeQuotaThreshold, Vendor3GPP}: "Time-Quota-Threshold", {CodeVolumeQuotaThreshold, Vendor3GPP}: "Volume-Quota-Threshold",
	{CodeTriggerType, Vendor3GPP}: "Trigger-Type", {CodeQuotaHoldingTime, Vendor3GPP}: "Quota-Holding-Time",
	{CodeReportingReason, Vendor3GPP}: "Reporting-Reason", {CodeServiceInformation, Vendor3GPP}: "Service-Information",
	{CodeIMSInformation, Vendor3GPP}: "IMS-Information", {CodeExpires, Vendor3GPP}: "Expires",
	{CodeAddressData, Vendor3GPP}: "Address-Data", {CodeAddressDomain, Vendor3GPP}: "Address-Domain",
	{CodeAddressType, Vendor3GPP}: "Address-Type", {CodeDomainName, Vendor3GPP}: "Domain-Name",
	{CodeRecipientAddress, Vendor3GPP}: "Recipient-Address", {CodeAddresseeType, Vendor3GPP}: "Addressee-Type",
	{CodeUnitQuotaThreshold, Vendor3GPP}:       "Unit-Quota-Threshold",
	{CodeCalledAssertedIdentity, Vendor3GPP}:   "Called-Asserted-Identity",
	{CodeRequestedPartyAddress, Vendor3GPP}:    "Requested-Party-Address",
	{CodeAccessNetworkInformation, Vendor3GPP}: "Access-Network-Information", {CodeTrigger, Vendor3GPP}: "Trigger",
	{CodeSMSInformation, Vendor3GPP}: "SMS-Information", {CodeDataCodingScheme, Vendor3GPP}: "Data-Coding-Scheme",
	{CodeDestinationInterface, Vendor3GPP}: "Destination-Interface", {CodeInterfaceID, Vendor3GPP}: "Interface-Id",
	{CodeInterfacePort, Vendor3GPP}: "Interface-Port", {CodeInterfaceText, Vendor3GPP}: "Interface-Text",
	{CodeInterfaceType, Vendor3GPP}: "Interface-Type", {CodeSMMessageType, Vendor3GPP}: "SM-Message-Type",
	{CodeOriginatorSCCPAddress, Vendor3GPP}: "Originator-SCCP-Address", {CodeOriginatorInterface, Vendor3GPP}: "Originator-Interface",
	{CodeRecipientSCCPAddress, Vendor3GPP}: "Recipient-SCCP-Address", {CodeReplyPathRequested, Vendor3GPP}: "Reply-Path-Requested",
	{CodeSMDischargeTime, Vendor3GPP}: "SM-Discharge-Time", {CodeSMProtocolID, Vendor3GPP}: "SM-Protocol-ID",
	{CodeSMStatus, Vendor3GPP}: "SM-Status", {CodeSMUserDataHeader, Vendor3GPP}: "SM-User-Data-Header",
	{CodeSMSNode, Vendor3GPP}: "SMS-Node", {CodeSMSCAddress, Vendor3GPP}: "SMSC-Address",
	{CodeClientAddress, Vendor3GPP}: "Client-Address", {CodeNumberOfMessagesSent, Vendor3GPP}: "Number-Of-Messages-Sent",
	{CodeRecipientInfo, Vendor3GPP}: "Recipient-Info", {CodeOriginatorReceivedAddress, Vendor3GPP}: "Originator-Received-Address",
	{CodeRecipientReceivedAddress, Vendor3GPP}: "Recipient-Received-Address", {CodeSMServiceType, Vendor3GPP}: "SM-Service-Type",
	{CodeSMSequenceNumber, Vendor3GPP}: "SM-Sequence-Number",
}

// AVPName is the name of an AVP code (vendor 0 for base AVPs), or
// "AVP(code)" / "AVP(code/vendor)" when it is not in the table.
func AVPName(code, vendor uint32) string {
	if n, ok := avpNames[avpKey{code, vendor}]; ok {
		return n
	}
	if vendor == 0 {
		return fmt.Sprintf("AVP(%d)", code)
	}
	return fmt.Sprintf("AVP(%d/%d)", code, vendor)
}
