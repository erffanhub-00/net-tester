# Security Policy

## Supported versions

Only the latest release and the current `main` branch receive security
fixes. Older releases are not patched; please update before reporting.

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub Security
Advisories ("Report a vulnerability" on this repository's Security tab).
Do not open a public issue for a security problem, and do not include
real credentials, tokens, or private network details in a report.

Helpful reports include the affected version or commit, the platform,
and the smallest reproduction you can share (for example, a crafted
`categories.json` or import file that triggers the issue).

This is a small, single-maintainer project, so responses are best
effort rather than under a fixed SLA. You will get an acknowledgement
once the report has been read, and credit in the fix commit/release
notes if you want it.

## Scope notes

net-tester probes hosts the user configures; testing a target you
typed or imported is the product's function. Reports about imported
config/target files, option injection, export files, TLS reporting,
or resource exhaustion from untrusted input are in scope.
