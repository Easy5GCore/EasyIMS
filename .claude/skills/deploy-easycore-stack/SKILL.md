---
name: deploy-easycore-stack
description: Use when deploying, rebuilding or upgrading the whole Easy5GCore stack (EasyManager, the EasyOpen5GS packet core, EasyIMS, EasyDNS and the EasyCore-ePDG), HA or single-node, L3 or L2. Points to the one central deploy skill and the canonical deployment workflows; this copy holds no procedure of its own.
---

# Deploy the Easy5GCore stack

This file is identical in the EasyOpen5GS and EasyIMS repositories. It no longer carries a procedure: the stack is
deployed by one central skill, so there is one implementation to keep right.

1. **The procedure**: the [Easy5GCore-Skill](https://github.com/Easy5GCore/Easy5GCore-Skill) repository, skill
   `easy5gcore` (install it as that repository's README says). It plans the addresses, creates the VMs through the
   hypervisor's API, installs EasyManager first, deploys the core, EasyDNS, EasyIMS and the ePDG through their APIs,
   then hands the cluster to EasyManager.
2. **The order and the reasons**: EasyManager's
   [deployment workflows](https://github.com/Easy5GCore/EasyManager/blob/main/docs/guides/deployment-workflows.md),
   the top source of truth for every setup (HA cluster in L3, single-node managed cluster, without EasyManager,
   standalone L3 and L2).
3. **The API of this product**: `api/openapi.json` in this repository, and the guides in `docs/guides/`.

Rules that hold whichever path you take:

- Everything by API: EasyManager's, then each product's and the ePDG kit's management API, and the hypervisor's for
  VMs. SSH only where the deployment workflows mark a step **SSH: unavoidable today**.
- Build every product from `main` of its Easy5GCore repository (`make dist`) until the next release.
- Finish configuring a product before EasyManager claims it: an owned product refuses other configuration writes
  (`409 managed_by_easymanager`).
- Never print secrets: passwords, tokens, owner codes, subscriber keys, SUCI private keys.
