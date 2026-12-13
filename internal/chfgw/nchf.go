package chfgw

// Nchf_ConvergedCharging data types (TS 32.291 §6.1.6, API v3), limited
// to the attributes the gateway sends or reads. Attribute names follow the
// spec's tables, including its capitalisation (nFName, iMSChargingInformation,
// sMSChargingInformation). Unknown attributes in answers are ignored.

// ChargingDataRequest is the body of Create, Update and Release
// (TS 32.291 §6.1.6.2.1.1, §6.1.6.2.3.1, §6.1.6.2.8.1).
type ChargingDataRequest struct {
	SubscriberIdentifier     string                  `json:"subscriberIdentifier,omitempty"`
	NFConsumerIdentification NFIdentification        `json:"nfConsumerIdentification"`
	InvocationTimeStamp      string                  `json:"invocationTimeStamp"`
	InvocationSequenceNumber uint32                  `json:"invocationSequenceNumber"`
	RetransmissionIndicator  bool                    `json:"retransmissionIndicator,omitempty"`
	OneTimeEvent             bool                    `json:"oneTimeEvent,omitempty"`
	OneTimeEventType         string                  `json:"oneTimeEventType,omitempty"`
	NotifyURI                string                  `json:"notifyUri,omitempty"`
	ServiceSpecificationInfo string                  `json:"serviceSpecificationInfo,omitempty"`
	MultipleUnitUsage        []MultipleUnitUsage     `json:"multipleUnitUsage,omitempty"`
	Triggers                 []Trigger               `json:"triggers,omitempty"`
	IMSChargingInformation   *IMSChargingInformation `json:"iMSChargingInformation,omitempty"`
	SMSChargingInformation   *SMSChargingInformation `json:"sMSChargingInformation,omitempty"`
}

// NFIdentification identifies the NF consumer (TS 32.291 §6.1.6.2.1.4).
type NFIdentification struct {
	NodeFunctionality string  `json:"nodeFunctionality"`
	NFName            string  `json:"nFName,omitempty"`
	NFIPv4Address     string  `json:"nFIPv4Address,omitempty"`
	NFFqdn            string  `json:"nFFqdn,omitempty"`
	NFPLMNID          *PlmnID `json:"nFPLMNID,omitempty"`
}

// PlmnID is TS 29.571 PlmnId.
type PlmnID struct {
	MCC string `json:"mcc"`
	MNC string `json:"mnc"`
}

// MultipleUnitUsage is one rating group's request and usage
// (TS 32.291 §6.1.6.2.1.5).
type MultipleUnitUsage struct {
	RatingGroup       uint32              `json:"ratingGroup"`
	RequestedUnit     *Units              `json:"requestedUnit,omitempty"`
	UsedUnitContainer []UsedUnitContainer `json:"usedUnitContainer,omitempty"`
}

// Units carries RequestedUnit (§6.1.6.2.1.9) and GrantedUnit
// (§6.1.6.2.1.11) amounts. ServiceSpecificUnit is SigScale's spelling,
// read always and sent with chf.legacy_unit_names.
type Units struct {
	TariffTimeChange     string  `json:"tariffTimeChange,omitempty"`
	Time                 *uint32 `json:"time,omitempty"`
	TotalVolume          *uint64 `json:"totalVolume,omitempty"`
	UplinkVolume         *uint64 `json:"uplinkVolume,omitempty"`
	DownlinkVolume       *uint64 `json:"downlinkVolume,omitempty"`
	ServiceSpecificUnits *uint64 `json:"serviceSpecificUnits,omitempty"`
	ServiceSpecificUnit  *uint64 `json:"serviceSpecificUnit,omitempty"`
}

func (u *Units) empty() bool {
	return u == nil || u.Time == nil && u.TotalVolume == nil && u.UplinkVolume == nil &&
		u.DownlinkVolume == nil && u.serviceUnits() == nil
}

// serviceUnits returns the service-specific units under either name.
func (u *Units) serviceUnits() *uint64 {
	if u == nil {
		return nil
	}
	if u.ServiceSpecificUnits != nil {
		return u.ServiceSpecificUnits
	}
	return u.ServiceSpecificUnit
}

// UsedUnitContainer reports used units (TS 32.291 §6.1.6.2.1.10).
type UsedUnitContainer struct {
	ServiceID                *uint32   `json:"serviceId,omitempty"`
	QuotaManagementIndicator string    `json:"quotaManagementIndicator,omitempty"`
	Triggers                 []Trigger `json:"triggers,omitempty"`
	TriggerTimestamp         string    `json:"triggerTimestamp,omitempty"`
	Time                     *uint32   `json:"time,omitempty"`
	TotalVolume              *uint64   `json:"totalVolume,omitempty"`
	UplinkVolume             *uint64   `json:"uplinkVolume,omitempty"`
	DownlinkVolume           *uint64   `json:"downlinkVolume,omitempty"`
	ServiceSpecificUnits     *uint64   `json:"serviceSpecificUnits,omitempty"`
	ServiceSpecificUnit      *uint64   `json:"serviceSpecificUnit,omitempty"`
	LocalSequenceNumber      uint32    `json:"localSequenceNumber"`
}

// Trigger is TS 32.291 §6.1.6.2.1.7.
type Trigger struct {
	TriggerType     string `json:"triggerType,omitempty"`
	TriggerCategory string `json:"triggerCategory"`
}

// ChargingDataResponse is the body of a Create or Update answer, and may be
// embedded in a 4xx answer (TS 32.291 §6.1.6.2.1.2).
type ChargingDataResponse struct {
	InvocationTimeStamp      string                    `json:"invocationTimeStamp,omitempty"`
	InvocationResult         *InvocationResult         `json:"invocationResult,omitempty"`
	InvocationSequenceNumber uint32                    `json:"invocationSequenceNumber,omitempty"`
	SessionFailover          string                    `json:"sessionFailover,omitempty"`
	MultipleUnitInformation  []MultipleUnitInformation `json:"multipleUnitInformation,omitempty"`
	Triggers                 []Trigger                 `json:"triggers,omitempty"`
}

// InvocationResult is TS 32.291 §6.1.6.2.1.6.
type InvocationResult struct {
	Error           *ProblemDetails `json:"error,omitempty"`
	FailureHandling string          `json:"failureHandling,omitempty"`
}

// MultipleUnitInformation is one rating group's answer
// (TS 32.291 §6.1.6.2.1.8).
type MultipleUnitInformation struct {
	ResultCode           string               `json:"resultCode,omitempty"`
	RatingGroup          uint32               `json:"ratingGroup"`
	GrantedUnit          *Units               `json:"grantedUnit,omitempty"`
	ValidityTime         *uint32              `json:"validityTime,omitempty"`
	QuotaHoldingTime     *uint32              `json:"quotaHoldingTime,omitempty"`
	FinalUnitIndication  *FinalUnitIndication `json:"finalUnitIndication,omitempty"`
	TimeQuotaThreshold   *uint32              `json:"timeQuotaThreshold,omitempty"`
	VolumeQuotaThreshold *uint64              `json:"volumeQuotaThreshold,omitempty"`
	UnitQuotaThreshold   *uint32              `json:"unitQuotaThreshold,omitempty"`
}

// FinalUnitIndication is TS 32.291 §6.1.6.2.1.12 (only the action is used).
type FinalUnitIndication struct {
	FinalUnitAction string `json:"finalUnitAction"`
}

// ProblemDetails is TS 29.571 ProblemDetails.
type ProblemDetails struct {
	Type          string         `json:"type,omitempty"`
	Title         string         `json:"title,omitempty"`
	Status        int            `json:"status,omitempty"`
	Detail        string         `json:"detail,omitempty"`
	Instance      string         `json:"instance,omitempty"`
	Cause         string         `json:"cause,omitempty"`
	InvalidParams []InvalidParam `json:"invalidParams,omitempty"`
}

// InvalidParam is TS 29.571 InvalidParam.
type InvalidParam struct {
	Param  string `json:"param"`
	Reason string `json:"reason,omitempty"`
}

// errorBody reads a 4xx body, which TS 32.291 lets be a ProblemDetails, a
// ChargingDataResponse, or (in practice) both merged.
type errorBody struct {
	ProblemDetails
	ChargingDataResponse
}

// ChargingNotifyRequest is TS 32.291 §6.1.6.2.1.3.
type ChargingNotifyRequest struct {
	NotificationType       string                   `json:"notificationType"`
	ReauthorizationDetails []ReauthorizationDetails `json:"reauthorizationDetails,omitempty"`
}

// ReauthorizationDetails is TS 32.291 §6.1.6.2.1.14.
type ReauthorizationDetails struct {
	ServiceID   *uint32 `json:"serviceId,omitempty"`
	RatingGroup *uint32 `json:"ratingGroup,omitempty"`
}

// IMSChargingInformation is TS 32.291 §6.1.6.2.8.3 (the attributes the
// Ro IMS-Information carries).
type IMSChargingInformation struct {
	EventType                    *SIPEventType             `json:"eventType,omitempty"`
	IMSNodeFunctionality         string                    `json:"iMSNodeFunctionality"`
	RoleOfNode                   string                    `json:"roleOfNode"`
	UserInformation              UserInformation           `json:"userInformation"`
	UserSessionID                string                    `json:"userSessionID,omitempty"`
	OutgoingSessionID            string                    `json:"outgoingSessionID,omitempty"`
	CallingPartyAddresses        []string                  `json:"callingPartyAddresses,omitempty"`
	CalledPartyAddress           string                    `json:"calledPartyAddress,omitempty"`
	RequestedPartyAddress        []string                  `json:"requestedPartyAddress,omitempty"`
	CalledAssertedIdentities     []string                  `json:"calledAssertedIdentities,omitempty"`
	TimeStamps                   string                    `json:"timeStamps,omitempty"`
	ApplicationServerInformation []string                  `json:"applicationServerInformation,omitempty"`
	InterOperatorIdentifier      []InterOperatorIdentifier `json:"interOperatorIdentifier,omitempty"`
	IMSChargingIdentifier        string                    `json:"imsChargingIdentifier,omitempty"`
	TrunkGroupID                 *TrunkGroupID             `json:"trunkGroupID,omitempty"`
	IMSServiceID                 string                    `json:"imsServiceId,omitempty"`
	AccessNetworkInformation     []string                  `json:"accessNetworkInformation,omitempty"`
	CauseCode                    *uint32                   `json:"causeCode,omitempty"`
	FromAddress                  string                    `json:"fromAddress,omitempty"`
}

// SIPEventType is TS 32.291 §6.1.6.2.8.4.
type SIPEventType struct {
	SIPMethod     string  `json:"sIPMethod,omitempty"`
	EventHeader   string  `json:"eventHeader,omitempty"`
	ExpiresHeader *uint32 `json:"expiresHeader,omitempty"`
}

// UserInformation is TS 32.291 §6.1.6.2.2.7.
type UserInformation struct {
	ServedGPSI string `json:"servedGPSI,omitempty"`
}

// InterOperatorIdentifier is TS 32.291 §6.1.6.2.8.7.
type InterOperatorIdentifier struct {
	OriginatingIOI string `json:"originatingIOI,omitempty"`
	TerminatingIOI string `json:"terminatingIOI,omitempty"`
}

// TrunkGroupID is TS 32.291 §6.1.6.2.8.11.
type TrunkGroupID struct {
	IncomingTrunkGroupID string `json:"incomingTrunkGroupID,omitempty"`
	OutgoingTrunkGroupID string `json:"outgoingTrunkGroupID,omitempty"`
}

// SMSChargingInformation is TS 32.291 §6.1.6.2.3.2 (the attributes the Ro
// SMS-Information carries).
type SMSChargingInformation struct {
	OriginatorInfo       *OriginatorInfo `json:"originatorInfo,omitempty"`
	RecipientInfo        []RecipientInfo `json:"recipientInfo,omitempty"`
	SMSCAddress          string          `json:"sMSCAddress,omitempty"`
	SMDataCodingScheme   *int32          `json:"sMDataCodingScheme,omitempty"`
	SMMessageType        string          `json:"sMMessageType,omitempty"`
	SMReplyPathRequested string          `json:"sMReplyPathRequested,omitempty"`
	SMUserDataHeader     string          `json:"sMUserDataHeader,omitempty"`
	SMStatus             string          `json:"sMStatus,omitempty"`
	SMDischargeTime      string          `json:"sMDischargeTime,omitempty"`
	NumberOfMessagesSent *uint32         `json:"numberofMessagesSent,omitempty"`
	SMSequenceNumber     *uint32         `json:"sMSequenceNumber,omitempty"`
}

// OriginatorInfo is TS 32.291 §6.1.6.2.3.3.
type OriginatorInfo struct {
	OriginatorSUPI            string         `json:"originatorSUPI,omitempty"`
	OriginatorGPSI            string         `json:"originatorGPSI,omitempty"`
	OriginatorReceivedAddress *SMAddressInfo `json:"originatorReceivedAddress,omitempty"`
	OriginatorSCCPAddress     string         `json:"originatorSCCPAddress,omitempty"`
	SMOriginatorInterface     *SMInterface   `json:"sMOriginatorInterface,omitempty"`
}

// RecipientInfo is TS 32.291 §6.1.6.2.3.4.
type RecipientInfo struct {
	RecipientSUPI            string             `json:"recipientSUPI,omitempty"`
	RecipientGPSI            string             `json:"recipientGPSI,omitempty"`
	RecipientOtherAddresses  []RecipientAddress `json:"recipientOtherAddresses,omitempty"`
	RecipientReceivedAddress *SMAddressInfo     `json:"recipientReceivedAddress,omitempty"`
	RecipientSCCPAddress     string             `json:"recipientSCCPAddress,omitempty"`
	SMDestinationInterface   *SMInterface       `json:"sMDestinationInterface,omitempty"`
	SMRecipientProtocolID    string             `json:"sMRecipientProtocolId,omitempty"`
}

// RecipientAddress is TS 32.291 §6.1.6.2.3.6.
type RecipientAddress struct {
	RecipientAddressInfo *SMAddressInfo `json:"recipientAddressInfo,omitempty"`
	SMAddresseeType      string         `json:"sMaddresseeType,omitempty"`
}

// SMAddressInfo is TS 32.291 §6.1.6.2.3.5.
type SMAddressInfo struct {
	SMAddressType   string           `json:"sMaddressType,omitempty"`
	SMAddressData   string           `json:"sMaddressData,omitempty"`
	SMAddressDomain *SMAddressDomain `json:"sMaddressDomain,omitempty"`
}

// SMAddressDomain is TS 32.291 §6.1.6.2.3.8.
type SMAddressDomain struct {
	DomainName     string `json:"domainName,omitempty"`
	IMSIMCCMNC3GPP string `json:"3GPPIMSIMCCMNC,omitempty"`
}

// SMInterface is TS 32.291 §6.1.6.2.3.9.
type SMInterface struct {
	InterfaceID   string `json:"interfaceId,omitempty"`
	InterfaceText string `json:"interfaceText,omitempty"`
	InterfacePort string `json:"interfacePort,omitempty"`
	InterfaceType string `json:"interfaceType,omitempty"`
}
