package api

import "github.com/paulmataruso/easyims/internal/owner"

// ownershipPolicy decides, for every write operation of the API (anything
// but GET and HEAD), whether EasyManager owns it:
//
//   - Area set: the operation changes configuration. While EasyManager owns
//     this node it answers 409 managed_by_easymanager to every caller but the
//     owner token and an owner single sign-on session.
//   - Exempt set (the reason says why): subscribers, local users and
//     passwords, alert acknowledgement, maintenance, diagnostics and tools,
//     read-only plans and previews, and the node-to-node pairing protocol.
//
// TestOwnershipPolicy walks the registered operations: an operation with no
// entry here fails it, so a new endpoint has to decide. At run time an
// operation with no entry is treated as owned (the safe side).
var ownershipPolicy = map[string]opOwnership{
	"createOwnerCode":             {Exempt: "ownership itself: the owner code, the claim, the owner's own operations and the release"}, // POST /owner/code
	"ownerClaim":                  {Exempt: "ownership itself: the owner code, the claim, the owner's own operations and the release"}, // POST /owner/claim
	"ownerClaimHello":             {Exempt: "ownership itself: the owner code, the claim, the owner's own operations and the release"}, // POST /owner/claim/hello
	"ownerSSO":                    {Exempt: "ownership itself: the owner code, the claim, the owner's own operations and the release"}, // POST /owner/sso
	"releaseOwner":                {Exempt: "ownership itself: the owner code, the claim, the owner's own operations and the release"}, // POST /owner/release
	"revokeOwnerCode":             {Exempt: "ownership itself: the owner code, the claim, the owner's own operations and the release"}, // DELETE /owner/code
	"rotateOwnerToken":            {Exempt: "ownership itself: the owner code, the claim, the owner's own operations and the release"}, // POST /owner/rotate
	"updateOwner":                 {Exempt: "ownership itself: the owner code, the claim, the owner's own operations and the release"}, // PUT /owner
	"putSwap":                     {Area: owner.AreaSystem},                                                                            // PUT /system/swap
	"putSysctl":                   {Area: owner.AreaSystem},                                                                            // PUT /system/sysctl
	"putAccess":                   {Area: owner.AreaSystem},                                                                            // PUT /system/access
	"putOSUpdatePolicy":           {Area: owner.AreaSystem},                                                                            // PUT /system/os-updates/policy
	"applyOSUpdates":              {Area: owner.AreaSystem},                                                                            // POST /system/os-updates/apply
	"growStorage":                 {Area: owner.AreaSystem},                                                                            // POST /system/storage/grow
	"setHostTime":                 {Area: owner.AreaSystem},                                                                            // POST /system/time/set
	"syncHostTime":                {Area: owner.AreaSystem},                                                                            // POST /system/time/sync
	"shutdownHost":                {Exempt: "power and service actions (operations, not configuration)"},                               // POST /system/shutdown
	"confirmOSJob":                {Exempt: "power and service actions (operations, not configuration)"},                               // POST /system/os-jobs/{id}/confirm
	"revertOSJob":                 {Exempt: "power and service actions (operations, not configuration)"},                               // POST /system/os-jobs/{id}/revert
	"cancelOSJob":                 {Exempt: "power and service actions (operations, not configuration)"},                               // POST /system/os-jobs/{id}/cancel
	"acceptBackupTargetHostKey":   {Area: owner.AreaBackup},                                                                            // POST /backup/targets/{id}/host-key/accept
	"acceptHostChanges":           {Area: owner.AreaSite},                                                                              // POST /ims/host-guard/accept
	"acknowledgeCrashes":          {Exempt: "alert acknowledgement"},                                                                   // POST /ims/health/crash-ack
	"acknowledgeEmergency":        {Exempt: "alert acknowledgement"},                                                                   // POST /ims/emergency-ack
	"addPasskey":                  {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/passkeys
	"applyBindings":               {Area: owner.AreaSite},                                                                              // POST /ims/bindings/apply
	"applyDNSHandover":            {Area: owner.AreaDNS},                                                                               // POST /dns/handover/apply
	"applyDraft":                  {Area: owner.AreaServices},                                                                          // POST /config/components/{component}/apply
	"applyNetwork":                {Area: owner.AreaNetwork},                                                                           // POST /network/apply
	"beginPasskeyRegistration":    {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/passkeys/options
	"beginTOTP":                   {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/totp/begin
	"cancelHAJoinCode":            {Area: owner.AreaHA},                                                                                // DELETE /ha/pairing/offer
	"cancelHAPairing":             {Area: owner.AreaHA},                                                                                // DELETE /ha/pairing/session
	"cancelSMSMessage":            {Exempt: "messages, queues and recipient lists (operations, not settings)"},                         // DELETE /sms/queue/{id}
	"cancelSMSSend":               {Exempt: "messages, queues and recipient lists (operations, not settings)"},                         // POST /sms/sends/{id}/cancel
	"cancelTestPhoneServicesTest": {Exempt: "diagnostics: call trace and the test phone"},                                              // POST /testphone/services-test/{id}/cancel
	"captureRoutingDrift":         {Exempt: "read-only plan, check or preview"},                                                        // POST /network/routing/drift/capture
	"changeOwnPassword":           {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/password
	"changeSettings":              {Area: owner.AreaServices},                                                                          // POST /config/components/{component}/draft/settings
	"checkBindings":               {Exempt: "read-only plan, check or preview"},                                                        // POST /ims/bindings/check
	"checkPacketCore":             {Exempt: "read-only plan, check or preview"},                                                        // POST /packet-core/checks
	"clearTrace":                  {Exempt: "diagnostics: call trace and the test phone"},                                              // DELETE /trace/messages
	"closeSubscriberBackup":       {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // DELETE /backups/subscribers/open/{session}
	"collectCallRecords":          {Exempt: "collecting records (read)"},                                                               // POST /call-records-collect
	"collectChargingRecords":      {Exempt: "collecting records (read)"},                                                               // POST /charging/records/collect
	"confirmBindingsTx":           {Area: owner.AreaSite},                                                                              // POST /ims/bindings/tx/{id}/confirm
	"confirmHAPairing":            {Area: owner.AreaHA},                                                                                // POST /ha/pairing/session/confirm
	"confirmNetwork":              {Area: owner.AreaNetwork},                                                                           // POST /network/transactions/{id}/confirm
	"confirmTOTP":                 {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/totp/confirm
	"createAlertChannel":          {Area: owner.AreaSystem},                                                                            // POST /alerts/channels
	"createBackupTarget":          {Area: owner.AreaBackup},                                                                            // POST /backup/targets
	"createFirstAdmin":            {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /setup/admin
	"createFullBackup":            {Area: owner.AreaBackup},                                                                            // POST /backups/full
	"createHAJoinCode":            {Area: owner.AreaHA},                                                                                // POST /ha/pairing/offer
	"createLogDestination":        {Area: owner.AreaSystem},                                                                            // POST /logs/destinations
	"createRole":                  {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /roles
	"createSMSList":               {Exempt: "messages, queues and recipient lists (operations, not settings)"},                         // POST /sms/lists
	"createSubscriber":            {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // POST /subscribers
	"createSubscriberBackup":      {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // POST /backups/subscribers
	"createToken":                 {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /tokens
	"createUser":                  {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /users
	"deleteAlertChannel":          {Area: owner.AreaSystem},                                                                            // DELETE /alerts/channels/{id}
	"deleteBackupTarget":          {Area: owner.AreaBackup},                                                                            // DELETE /backup/targets/{id}
	"deleteFullBackup":            {Area: owner.AreaBackup},                                                                            // DELETE /backups/full/{name}
	"deleteLogDestination":        {Area: owner.AreaSystem},                                                                            // DELETE /logs/destinations/{id}
	"deleteMMSMessage":            {Exempt: "messages, queues and recipient lists (operations, not settings)"},                         // DELETE /mms/messages/{id}
	"deleteMailboxMessage":        {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // DELETE /subscribers/{imsi}/voicemail/messages/{folder}/{id}
	"deleteOpen5GSDump":           {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // DELETE /open5gs/dumps/{id}
	"deletePasskey":               {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/passkeys/{id}/delete
	"deleteRole":                  {Exempt: "local users, passwords, sign-in and tokens"},                                              // DELETE /roles/{id}
	"deleteSMSList":               {Exempt: "messages, queues and recipient lists (operations, not settings)"},                         // DELETE /sms/lists/{id}
	"deleteSubscriber":            {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // DELETE /subscribers/{imsi}
	"deleteSubscriberBackup":      {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // DELETE /backups/subscribers/{name}
	"deleteUser":                  {Exempt: "local users, passwords, sign-in and tokens"},                                              // DELETE /users/{id}
	"deployCharging":              {Area: owner.AreaCharging},                                                                          // POST /charging/deploy
	"deployIMS":                   {Area: owner.AreaSite},                                                                              // POST /ims/deploy
	"deployMMS":                   {Area: owner.AreaServices},                                                                          // POST /mms/deploy
	"deployMMTel":                 {Area: owner.AreaServices},                                                                          // POST /mmtel/deploy
	"deployPSTN":                  {Area: owner.AreaPSTN},                                                                              // POST /pstn/deploy
	"deploySMS":                   {Area: owner.AreaServices},                                                                          // POST /sms/deploy
	"deployWiFi":                  {Area: owner.AreaServices},                                                                          // POST /wifi/deploy
	"deregisterSubscriber":        {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // POST /subscribers/{imsi}/deregister
	"disableTOTP":                 {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/totp/disable
	"discardDraft":                {Area: owner.AreaServices},                                                                          // DELETE /config/components/{component}/draft
	"discardFullBackupInspection": {Area: owner.AreaBackup},                                                                            // DELETE /backups/full/inspect/{stage}
	"dismissRestoredNetwork":      {Area: owner.AreaNetwork},                                                                           // DELETE /network/restored
	"dissolveHAPair":              {Area: owner.AreaHA},                                                                                // POST /ha/dissolve
	"fetchBackupTargetHostKey":    {Exempt: "read-only plan, check or preview"},                                                        // POST /backup/targets/{id}/host-key/fetch
	"finishHALeave":               {Area: owner.AreaHA},                                                                                // POST /ha/leave/finish
	"forceHARelease":              {Area: owner.AreaHA},                                                                                // POST /ha/force
	"generateBackupAgeKey":        {Area: owner.AreaBackup},                                                                            // POST /backup/schedule/age-key
	"haPeerBundle":                {Exempt: "node-to-node pairing protocol (the peer proves itself)"},                                  // POST /ha/pairing/peer/bundle
	"haPeerHello":                 {Exempt: "node-to-node pairing protocol (the peer proves itself)"},                                  // POST /ha/pairing/peer/hello
	"haPeerRekey":                 {Exempt: "node-to-node pairing protocol (the peer proves itself)"},                                  // POST /ha/pairing/peer/rekey
	"haPeerRetry":                 {Exempt: "node-to-node pairing protocol (the peer proves itself)"},                                  // POST /ha/pairing/peer/retry
	"hangUpTestPhoneCall":         {Exempt: "diagnostics: call trace and the test phone"},                                              // POST /testphone/calls/{id}/hangup
	"importOpen5GS":               {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // POST /open5gs/import
	"imsSiteNames":                {Exempt: "read-only plan, check or preview"},                                                        // POST /ims/site/names
	"inspectFullBackup":           {Exempt: "read-only plan, check or preview"},                                                        // POST /backups/full/inspect
	"issueMMSLink":                {Exempt: "messages, queues and recipient lists (operations, not settings)"},                         // POST /mms/phones/{msisdn}/token
	"stageTLS":                    {Area: owner.AreaSystem},                                                                            // POST /system/tls/stage
	"activateTLS":                 {Area: owner.AreaSystem},                                                                            // POST /system/tls/activate
	"discardStagedTLS":            {Area: owner.AreaSystem},                                                                            // DELETE /system/tls/stage
	"createOwnerPinAck":           {Exempt: "ownership itself: the owner acknowledges a staged TLS key"},                               // POST /owner/pins/ack
	"issueTLS":                    {Area: owner.AreaSystem},                                                                            // POST /system/tls/issue
	"login":                       {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/login
	"loginPasskey":                {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/login/passkey
	"loginPasskeyOptions":         {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/login/passkey/options
	"loginTOTP":                   {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/login/totp
	"logout":                      {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/logout
	"lookupDNS":                   {Exempt: "read-only plan, check or preview"},                                                        // POST /dns/lookup
	"openSubscriberBackup":        {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // POST /backups/subscribers/open
	"pairCoreLink":                {Area: owner.AreaLink},                                                                              // POST /packet-core/link/pair
	"passkeySignIn":               {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/passkey-signin
	"passkeySignInOptions":        {Exempt: "local users, passwords, sign-in and tokens"},                                              // POST /auth/passkey-signin/options
	"placeTestPhoneCall":          {Exempt: "diagnostics: call trace and the test phone"},                                              // POST /testphone/calls
	"planAddresses":               {Exempt: "read-only plan, check or preview"},                                                        // POST /ims/addressing/plan
	"planAddressingHost":          {Exempt: "read-only plan, check or preview"},                                                        // POST /ims/addressing/host-plan
	"planAddressingHostL2":        {Exempt: "read-only plan, check or preview"},                                                        // POST /ims/addressing/host-plan-l2
	"previewHistoryRollback":      {Exempt: "read-only plan, check or preview"},                                                        // POST /history/{kind}/versions/{id}/preview
	"previewIMSSite":              {Exempt: "read-only plan, check or preview"},                                                        // POST /ims/site/preview
	"previewNetwork":              {Exempt: "read-only plan, check or preview"},                                                        // POST /network/preview
	"previewRollback":             {Exempt: "read-only plan, check or preview"},                                                        // POST /config/components/{component}/rollback/preview
	"previewSMSSend":              {Exempt: "messages, queues and recipient lists (operations, not settings)"},                         // POST /sms/send/preview
	"probeCharging":               {Exempt: "diagnostics and test sends"},                                                              // POST /charging/probe
	"provisionMMTel":              {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // POST /mmtel/provision
	"publishDNSRecords":           {Area: owner.AreaDNS},                                                                               // POST /dns/publish
	"putAlertRules":               {Area: owner.AreaSystem},                                                                            // PUT /alerts/rules
	"putBackupSchedule":           {Area: owner.AreaBackup},                                                                            // PUT /backup/schedule
	"putBackupSettings":           {Area: owner.AreaBackup},                                                                            // PUT /backup/settings
	"putCallRecordSettings":       {Area: owner.AreaCharging},                                                                          // PUT /call-records-settings
	"putChargingRecordSettings":   {Area: owner.AreaCharging},                                                                          // PUT /charging/records/settings
	"putDraftFile":                {Area: owner.AreaServices},                                                                          // PUT /config/components/{component}/draft/file
	"putHostSettings":             {Area: owner.AreaSystem},                                                                            // PUT /system/host
	"putHostTime":                 {Area: owner.AreaSystem},                                                                            // PUT /system/time
	"putHostTimeCore":             {Area: owner.AreaSystem},                                                                            // PUT /system/time/core
	"putMailbox":                  {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                            // PUT /subscribers/{imsi}/voicemail
	"putPacketCoreProfile":        {Area: owner.AreaLink},                                                                              // PUT /packet-core/profile
	"putPacketCoreRouting":        {Area: owner.AreaLink},                                                                              // PUT /packet-core/core-routing
	"putTestPhone":                {Exempt: "diagnostics: call trace and the test phone"},                                              // PUT /testphone
	"putTraceSettings":            {Exempt: "diagnostics: call trace and the test phone"},                                              // PUT /trace/settings
	"uploadRelease":               {Exempt: "an operational action, not a configuration change: release upload, install and rollback"},
	"deleteRelease":               {Exempt: "an operational action, not a configuration change: release upload, install and rollback"},
	"startUpgrade":                {Exempt: "an operational action, not a configuration change: release upload, install and rollback"},
	"rollbackUpgrade":             {Exempt: "an operational action, not a configuration change: release upload, install and rollback"},
	"rebootHost":                  {Exempt: "power and service actions (operations, not configuration)"},                        // POST /system/reboot
	"refreshBGPNeighbor":          {Area: owner.AreaNetwork},                                                                    // POST /network/routing/bgp/neighbors/{address}/refresh
	"rekeyHAPairLink":             {Area: owner.AreaHA},                                                                         // POST /ha/rekey
	"removeTestPhoneLines":        {Exempt: "diagnostics: call trace and the test phone"},                                       // DELETE /testphone/lines
	"renamePasskey":               {Exempt: "local users, passwords, sign-in and tokens"},                                       // PATCH /auth/passkeys/{id}
	"requeueMMSMessage":           {Exempt: "messages, queues and recipient lists (operations, not settings)"},                  // POST /mms/messages/{id}/requeue
	"reseedHAStandby":             {Area: owner.AreaHA},                                                                         // POST /ha/reseed
	"resendMailboxMWI":            {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // POST /subscribers/{imsi}/voicemail/mwi
	"resetTestPhoneLines":         {Exempt: "diagnostics: call trace and the test phone"},                                       // POST /testphone/reset-lines
	"resetUserMFA":                {Exempt: "local users, passwords, sign-in and tokens"},                                       // POST /users/{id}/mfa/reset
	"restartOSUpdateServices":     {Area: owner.AreaUpgrades},                                                                   // POST /system/os-updates/restart
	"restoreFullBackup":           {Area: owner.AreaBackup},                                                                     // POST /backups/full/restore
	"restoreRevision":             {Area: owner.AreaServices},                                                                   // POST /config/revisions/{id}/restore
	"restoreSubscriberBackup":     {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // POST /backups/subscribers/restore
	"restoreTestPhoneServices":    {Exempt: "diagnostics: call trace and the test phone"},                                       // POST /testphone/services-test/restore
	"retryHAPairing":              {Area: owner.AreaHA},                                                                         // POST /ha/pairing/session/retry
	"retrySMSMessage":             {Exempt: "messages, queues and recipient lists (operations, not settings)"},                  // POST /sms/queue/{id}/retry
	"revealMMSMessage":            {Exempt: "messages, queues and recipient lists (operations, not settings)"},                  // POST /mms/messages/{id}/reveal
	"revealSMSMessage":            {Exempt: "messages, queues and recipient lists (operations, not settings)"},                  // POST /sms/messages/{id}/reveal
	"revealSMSSend":               {Exempt: "messages, queues and recipient lists (operations, not settings)"},                  // POST /sms/sends/{id}/reveal
	"revertBindingsTx":            {Area: owner.AreaSite},                                                                       // POST /ims/bindings/tx/{id}/revert
	"revertDNSHandover":           {Area: owner.AreaDNS},                                                                        // POST /dns/handover/revert
	"revertNetwork":               {Area: owner.AreaNetwork},                                                                    // POST /network/transactions/{id}/revert
	"reviewBindings":              {Exempt: "read-only plan, check or preview"},                                                 // POST /ims/bindings/review
	"reviewDraft":                 {Exempt: "read-only plan, check or preview"},                                                 // POST /config/components/{component}/review
	"revokeMMSLink":               {Exempt: "messages, queues and recipient lists (operations, not settings)"},                  // DELETE /mms/phones/{msisdn}/token
	"revokeToken":                 {Exempt: "local users, passwords, sign-in and tokens"},                                       // DELETE /tokens/{id}
	"rollback":                    {Area: owner.AreaServices},                                                                   // POST /config/components/{component}/rollback
	"rollbackHistory":             {Area: owner.AreaServices},                                                                   // POST /history/{kind}/versions/{id}/rollback
	"rollbackSubscriberServices":  {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // POST /subscribers/{imsi}/services/rollback
	"rotateBackupTargetKey":       {Area: owner.AreaBackup},                                                                     // POST /backup/targets/{id}/rotate-key
	"rotateSecret":                {Area: owner.AreaSecrets},                                                                    // POST /secrets/{name}/rotate
	"runBackupNow":                {Area: owner.AreaBackup},                                                                     // POST /backup/schedule/run
	"runHistoryScrub":             {Area: owner.AreaSecrets},                                                                    // POST /secrets/history-scrub
	"runTestPhone":                {Exempt: "diagnostics: call trace and the test phone"},                                       // POST /testphone/run
	"saveBindings":                {Area: owner.AreaSite},                                                                       // PUT /ims/bindings
	"saveCharging":                {Area: owner.AreaCharging},                                                                   // PUT /charging
	"saveIMSSite":                 {Area: owner.AreaSite},                                                                       // PUT /ims/site
	"saveMMS":                     {Area: owner.AreaServices},                                                                   // PUT /mms
	"saveMMTel":                   {Area: owner.AreaServices},                                                                   // PUT /mmtel
	"savePSTN":                    {Area: owner.AreaPSTN},                                                                       // PUT /pstn
	"saveSMS":                     {Area: owner.AreaServices},                                                                   // PUT /sms
	"saveSMSSendSettings":         {Area: owner.AreaServices},                                                                   // PUT /sms/send/settings
	"saveWiFi":                    {Area: owner.AreaServices},                                                                   // PUT /wifi
	"scanOpen5GS":                 {Exempt: "read-only plan, check or preview"},                                                 // POST /open5gs/scan
	"scanOpen5GSDump":             {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // POST /open5gs/dumps/{id}/scan
	"sendMMSTest":                 {Exempt: "diagnostics and test sends"},                                                       // POST /mms/test
	"sendSMS":                     {Exempt: "messages, queues and recipient lists (operations, not settings)"},                  // POST /sms/send
	"sendSMSTest":                 {Exempt: "diagnostics and test sends"},                                                       // POST /sms/test
	"serviceAction":               {Exempt: "power and service actions (operations, not configuration)"},                        // POST /services/{unit}/action
	"setHAMaintenance":            {Exempt: "maintenance on/off"},                                                               // POST /ha/maintenance
	"postHAPeerAudit":             {Exempt: "the standby sends the audit of its owner-token scope; MAC-signed by the pair key"}, // POST /ha/peer/audit
	"setHATransitBFD":             {Area: owner.AreaHA},                                                                         // PUT /ha/settings/transit-bfd
	"setHAUpstream":               {Area: owner.AreaHA},                                                                         // PUT /ha/settings/upstream
	"setMMSStaticIP":              {Exempt: "messages, queues and recipient lists (operations, not settings)"},                  // PUT /mms/phones/{msisdn}/static-ip
	"setMailboxPIN":               {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // POST /subscribers/{imsi}/voicemail/pin
	"setSecret":                   {Area: owner.AreaSecrets},                                                                    // PUT /secrets/{name}
	"setSignInPolicy":             {Exempt: "local users, passwords, sign-in and tokens"},                                       // PUT /auth/policy
	"setSubscriberDND":            {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // PUT /subscribers/{imsi}/services/dnd
	"setSubscriberKeys":           {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // PUT /subscribers/{imsi}/keys
	"setSubscriberSIMSecrets":     {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // PUT /subscribers/{imsi}/sim-secrets
	"setSubscriberServices":       {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // PUT /subscribers/{imsi}/services
	"setSubscriberServicesXML":    {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // PUT /subscribers/{imsi}/services/xml
	"setSubscriberUtPassword":     {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // PUT /subscribers/{imsi}/services/ut-password
	"setUserPassword":             {Exempt: "local users, passwords, sign-in and tokens"},                                       // POST /users/{id}/password
	"setWatchdog":                 {Area: owner.AreaSite},                                                                       // PUT /ims/watchdog
	"startCoreImport":             {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // POST /packet-core/link/subscribers/import
	"startHAPairing":              {Area: owner.AreaHA},                                                                         // POST /ha/pairing/session
	"startTestPhoneServicesTest":  {Exempt: "diagnostics: call trace and the test phone"},                                       // POST /testphone/services-test
	"startTrace":                  {Exempt: "diagnostics: call trace and the test phone"},                                       // POST /trace/start
	"stopTrace":                   {Exempt: "diagnostics: call trace and the test phone"},                                       // POST /trace/stop
	"switchoverHA":                {Area: owner.AreaHA},                                                                         // POST /ha/switchover
	"switchoverHACluster":         {Area: owner.AreaHA},                                                                         // POST /ha/cluster/switchover
	"testAlertChannel":            {Exempt: "diagnostics and test sends"},                                                       // POST /alerts/channels/{id}/test
	"testBackupTarget":            {Exempt: "read-only plan, check or preview"},                                                 // POST /backup/targets/{id}/test
	"testLogDestination":          {Exempt: "diagnostics and test sends"},                                                       // POST /logs/destinations/{id}/test
	"testOSPFMTU":                 {Exempt: "diagnostics and test sends"},                                                       // POST /network/routing/ospf/mtu-test
	"testPSTNNumber":              {Exempt: "read-only plan, check or preview"},                                                 // POST /pstn/test
	"unlinkCoreLink":              {Area: owner.AreaLink},                                                                       // DELETE /packet-core/link
	"updateAlertChannel":          {Area: owner.AreaSystem},                                                                     // PUT /alerts/channels/{id}
	"updateBackupTarget":          {Area: owner.AreaBackup},                                                                     // PUT /backup/targets/{id}
	"updateLogDestination":        {Area: owner.AreaSystem},                                                                     // PUT /logs/destinations/{id}
	"updateRole":                  {Exempt: "local users, passwords, sign-in and tokens"},                                       // PUT /roles/{id}
	"updateSMSList":               {Exempt: "messages, queues and recipient lists (operations, not settings)"},                  // PUT /sms/lists/{id}
	"updateSubscriber":            {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // PATCH /subscribers/{imsi}
	"updateUser":                  {Exempt: "local users, passwords, sign-in and tokens"},                                       // PATCH /users/{id}
	"uploadFullBackup":            {Area: owner.AreaBackup},                                                                     // POST /backups/full/upload
	"uploadOpen5GSDump":           {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // POST /open5gs/dumps
	"uploadSubscriberBackup":      {Exempt: "subscribers: HSS edits, import/export and subscriber backups"},                     // POST /backups/subscribers/upload
	"uploadTLS":                   {Area: owner.AreaSystem},                                                                     // PUT /system/tls
}
