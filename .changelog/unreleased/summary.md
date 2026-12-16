Provenance Blockchain version `v1.33.0` contains some exciting new features, improvements and bug fixes.

---

> [!WARNING]
> **Action required: Linux release binaries now require glibc 2.34 or newer**
>
> Starting with this release, the Linux release build has moved from Ubuntu 20.04 to Ubuntu 22.04.
> As a result, the `provenanced` binary in the Linux release zip now requires **glibc 2.34 or newer**.
>
> Before this release's upgrade height, validators and node operators who use the published Linux release binaries must confirm that their hosts meet this requirement:
>
> ```bash
> ldd --version
> ```
>
> If it reports a version older than 2.34, upgrade the operating system (e.g. to Ubuntu 22.04+, Debian 12+, or RHEL/Rocky/Alma 9+) **before the upgrade height**.
> Hosts on Ubuntu 20.04, Debian 11, or RHEL/Rocky/Alma 8 are affected.
> On a host that hasn't been upgraded, the new binary will fail to start with an error like ``version `GLIBC_2.34' not found``, and the node will halt at the upgrade height.
> If you use Cosmovisor with auto-download, it will download the new binary but won't be able to run it.
>
> To check compatibility ahead of time, download this release's Linux zip onto a non-validating host with the same OS and run `bin/provenanced version`. If it prints a version, the host is compatible.
>
> Nodes built from source, or run from the official Docker images, are not affected.

---
