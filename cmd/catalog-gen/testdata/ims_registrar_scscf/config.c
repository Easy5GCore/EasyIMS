/*
 * $Id$
 * This file is part of SIP-router, a free SIP server.
 *
 * SIP-router is free software; you can redistribute it and/or modify
 * it under the terms of the GNU General Public License as published by
 * the Free Software Foundation; either version 2 of the License, or
 * (at your option) any later version
 *
 * SIP-router is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program; if not, write to the Free Software
 * Foundation, Inc., 51 Franklin Street, Fifth Floor, Boston, MA  02110-1301  USA
 *
 */

/*!
 * \file
 * \brief Registrar :: Configuration
 * \ingroup Registrar
 */


#include "../../core/cfg/cfg.h"
#include "../../core/parser/msg_parser.h" /* method types */

#include "config.h"

struct cfg_group_registrar default_registrar_cfg = {
		.default_expires = 3600,	/* default_expires */
		.default_expires_range = 0, /* default_expires_range */
		.min_expires = 60,			/* min_expires */
		.max_expires = 600000,		/* max_expires */
		.em_default_expires = 1800, /* emergency contact default expires */
		.em_max_expires = 3600,		/* emergency contact max expires */
		.em_min_expires = 0,		/* emergency contact min expires */
		.max_contacts = 0,			/* max_contacts */
		.retry_after = 0,			/* retry_after */
		.case_sensitive = 0,		/* case_sensitive */
		.default_q = Q_UNSPECIFIED, /* default_q */
		.append_branches = 1,		/* append_branches */
		.realm_pref = ""			/* realm_pref */
};

