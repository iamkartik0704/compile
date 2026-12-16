# Security policy

## Supported line

Security fixes target the current Wails release line. The Electron baseline is preserved for source and release history. Any future maintenance release from the Electron line should have its own update channel.

## Report a vulnerability

Use [GitHub private vulnerability reporting](https://github.com/iamkartik0704/compile/security/advisories/new) when the repository makes it available. Include the tag or commit, operating system, affected feature, expected impact, and relevant logs with credentials removed. Contact the maintainer privately if private reporting is unavailable.

## Desktop and release boundaries

The IDE supports terminals, debuggers, Git operations, and other tools that run with the current user's permissions. Open trusted projects in the native editor. The Docker-backed runner is a separate execution path with network, capability, filesystem, and resource restrictions.

Keep the noVNC desktop on host loopback. Store account sessions and provider credentials through the native operating system keyring. Public frontend configuration is embedded into builds. Registry, signing, and Supabase service-role credentials belong in the relevant service's protected credential store.

Check release hashes against `SHA256SUMS.txt` from the chosen release and verify platform signatures before installing a release build.
