
usrloc_api_t ul; /*!< Structure containing pointers to usrloc functions*/

char *scscf_user_data_dtd = 0; /* Path to "CxDataType.dtd" */
char *scscf_user_data_xsd =
		0; /* Path to "CxDataType_Rel6.xsd" or "CxDataType_Rel7.xsd" */
int scscf_support_wildcardPSI = 0;
int store_data_on_dereg =
		0; /**< should we store SAR data on de-registration  */
unsigned int send_vs_callid_avp =
		1; /* flag to enable/disable proprietary use of a callid AVP. TODO: add call-id as per TS129.229 */
int skip_multiple_bindings_on_reg_resp =
		0; /* For RE-REGISTRATION in 200 OK add only the current contact and skip all other bindings */

int ue_unsubscribe_on_dereg =
		0; /*many UEs do not unsubscribe on de reg - therefore we should remove their subscription and not send a notify
				   Some UEs do unsubscribe then everything is fine*/

int user_data_always = 0; /* Always Reports that user data is missing to HSS */

int error_reply_code = 500; /**< Error-Reply-Code */

/* parameters storage */
str cxdx_dest_realm = str_init("ims.smilecoms.com");

//Only used if we want to force the Rx peer
//Usually this is configured at a stack level and the first request uses realm routing
str cxdx_forced_peer = {0, 0};

str scscf_name_str = str_init(
		"sip:scscf2.ims.smilecoms.com:6060"); /* default scscf_name - actual should be set via parameter*/
str scscf_serviceroute_uri_str; /* Service Route URI */

char *domain = "location"; ///TODO should be configurable mod param

struct _pv_req_data _pv_treq;

/*! \brief Module init & destroy function */
static int mod_init(void);
static int child_init(int);
static void mod_destroy(void);
static int w_save2(struct sip_msg *_m, char *_route, char *_d);
static int w_save3(struct sip_msg *_m, char *_route, char *_d, char *mode);
static int w_save4(
		struct sip_msg *_m, char *_route, char *_d, char *mode, char *_cflags);
static int w_assign_server_unreg(
		struct sip_msg *_m, char *_route, char *_d, char *_direction);
static int w_lookup(struct sip_msg *_m, char *_d, char *_p2);
static int w_lookup_ue_type(struct sip_msg *_m, char *_d, char *_p2);
static int w_lookup_path_to_contact(struct sip_msg *_m, char *contact_uri);

/*! \brief Fixup functions */
static int domain_fixup(void **param, int param_no);
static int assign_save_fixup3_async(void **param, int param_no);
static int assign_save_fixup_free(void **param, int param_no);
static int free_uint_fixup(void **param, int param_no);
static int save_fixup4(void **param, int param_no);
static int unreg_fixup(void **param, int param_no);
static int unreg_fixup_free(void **param, int param_no);
static int fetchc_fixup(void **param, int param_no);
static int fetchc_fixup_free(void **param, int param_no);
/*! \brief Functions */
static int add_sock_hdr(struct sip_msg *msg, char *str, char *foo);

AAAMessage *callback_cdp_request(AAAMessage *request, void *param);

int tcp_persistent_flag = -1; /*!< if the TCP connection should be kept open */
int method_filtering =
		0; /*!< if the looked up contacts should be filtered based on supported methods */
int path_enabled = 0; /*!< if the Path HF should be handled */
int path_mode =
		PATH_MODE_STRICT; /*!< if the Path HF should be inserted in the reply.
 			*   - STRICT (2): always insert, error if no support indicated in request
 			*   - LAZY   (1): insert only if support indicated in request
 			*   - OFF    (0): never insert */

int path_use_params =
		0; /*!< if the received- and nat-parameters of last Path uri should be used
 						 * to determine if UAC is nat'ed */

char *aor_avp_param =
		0; /*!< if instead of extacting the AOR from the request, it should be
 						 * fetched via this AVP ID */
avp_flags_t aor_avp_type = 0;
avp_name_t aor_avp_name;

 */
static param_export_t params[] = {
	{"default_expires", PARAM_INT, &default_registrar_cfg.default_expires},
	{"default_expires_range", PARAM_INT, &default_registrar_cfg.default_expires_range},
	{"min_expires", PARAM_INT, &default_registrar_cfg.min_expires},
	{"max_expires", PARAM_INT, &default_registrar_cfg.max_expires},
	{"em_default_expires", PARAM_INT, &default_registrar_cfg.em_default_expires},
	{"em_max_expires", PARAM_INT, &default_registrar_cfg.em_max_expires},
	{"em_min_expires", PARAM_INT, &default_registrar_cfg.em_min_expires},
	{"default_q", PARAM_INT, &default_registrar_cfg.default_q},
	{"append_branches", PARAM_INT, &default_registrar_cfg.append_branches},
	{"case_sensitive", PARAM_INT, &default_registrar_cfg.case_sensitive},
	{"realm_prefix", PARAM_STRING, &default_registrar_cfg.realm_pref},
	{"received_param", PARAM_STR, &rcv_param},
	{"received_avp", PARAM_STRING, &rcv_avp_param},
	{"aor_avp", PARAM_STRING, &aor_avp_param},
	{"reg_callid_avp", PARAM_STRING, &reg_callid_avp_param},
	{"max_contacts", PARAM_INT, &default_registrar_cfg.max_contacts},
	{"retry_after", PARAM_INT, &default_registrar_cfg.retry_after},
	{"sock_flag", PARAM_INT, &sock_flag},
	{"sock_hdr_name", PARAM_STR, &sock_hdr_name},
	{"method_filtering", PARAM_INT, &method_filtering},
	{"use_path", PARAM_INT, &path_enabled},
	{"path_mode", PARAM_INT, &path_mode},
	{"path_use_received", PARAM_INT, &path_use_params},
	{"user_data_dtd", PARAM_STRING, &scscf_user_data_dtd},
	{"user_data_xsd", PARAM_STRING, &scscf_user_data_xsd},
	{"support_wildcardPSI", PARAM_INT, &scscf_support_wildcardPSI},
	{"scscf_name", PARAM_STR, &scscf_name_str}, //TODO: need to set this to default
	{"store_profile_dereg", PARAM_INT, &store_data_on_dereg},
	{"cxdx_forced_peer", PARAM_STR, &cxdx_forced_peer},
	{"cxdx_dest_realm", PARAM_STR, &cxdx_dest_realm},
	{"subscription_default_expires", PARAM_INT, &subscription_default_expires},
	{"subscription_min_expires", PARAM_INT, &subscription_min_expires},
	{"subscription_max_expires", PARAM_INT, &subscription_max_expires},
	{"expires_buffer_percent", PARAM_INT, &contact_expires_buffer_percentage},
	{"ue_unsubscribe_on_dereg", PARAM_INT, &ue_unsubscribe_on_dereg},
	{"subscription_expires_range", PARAM_INT, &subscription_expires_range},
	{"user_data_always", PARAM_INT, &user_data_always},
	{"error_reply_code", PARAM_INT, &error_reply_code},
	{"notification_list_size_threshold", PARAM_INT, &notification_list_size_threshold},
	{"max_notification_list_size", PARAM_INT, &max_notification_list_size},
	{"notification_processes", PARAM_INT, &notification_processes},
	{"send_vs_callid_avp", PARAM_INT, &send_vs_callid_avp},
	{"skip_multiple_bindings_on_reg_resp", PARAM_INT, &skip_multiple_bindings_on_reg_resp},
	{0, 0, 0}
};

