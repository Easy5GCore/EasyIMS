# EasyIMS

EasyIMS is a bare-metal IMS appliance for VoLTE and VoNR. It packages and manages Kamailio (P/I/S-CSCF, TAS, SBC), pyHSS, RTPengine and DNS on one Ubuntu server, with a web console as the management plane. The console works on the live system the way Cockpit does: every setting of every IMS component can be changed in the GUI, and any config file can be edited directly in an Advanced mode.

EasyIMS provides only the IMS side. The packet core (EPC/5GC) belongs to the user. Open5GS is the first-class core, and EasyIMS connects to it only through standard interfaces (Gm, Rx, N5).

> **Status: under active development.** Nothing here is released or verified yet. Features are labelled "built, unverified" until the test phase verifies them.

## Documentation

- [Architecture overview](docs/architecture/01-system-overview.md)
- [Architecture decision records](docs/decisions/README.md)
- [Roadmap](docs/implementation/roadmap.md) · [Risks and open questions](docs/implementation/risks-and-open-questions.md) · [Test strategy](docs/implementation/test-strategy.md)

## Contributing

Work on feature branches and open pull requests into `main`; never push to `main` directly. Use [Conventional Commits](https://www.conventionalcommits.org/) for commit messages.
