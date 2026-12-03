# BMC TLS certificate verification

bmclib, which Rufio talks to BMCs through, does not verify TLS certificates unless asked, and Rufio
did not ask. So a connection's `insecureTLS: false` (the default) has meant nothing: Rufio would talk
to anything that answered on the BMC's address.

## Turning verification on

| Flag | Helm value (`deployment.envs.rufio`) | Meaning |
| --- | --- | --- |
| `--rufio-verify-bmc-tls` | `verifyBmcTls` | verify the certificate of every BMC whose connection does not set `insecureTLS: true` |
| `--rufio-bmc-ca-file` | `bmcCaFile` | PEM file of certificate authorities BMC certificates may chain to, in addition to the system ones |

With verification on:

- a connection with `insecureTLS: true` is not verified, as before;
- every other HTTPS connection (Redfish, vendor APIs) must present a certificate that chains to the
  system CAs or to the CA file, and whose name matches the address in the connection;
- the IPMI and Intel AMT providers are not used for a verified connection unless its
  `providerOptions.preferredOrder` names them. IPMI has no TLS, and the AMT library accepts any
  certificate, so without this a BMC whose certificate fails verification would quietly be reached
  over IPMI or AMT instead. Naming them in `preferredOrder` is choosing them knowingly.

Rufio refuses to start when the CA file cannot be read or holds no certificate.

While verification is off, Rufio logs once per BMC host that its certificate is not verified although
its connection does not set `insecureTLS`, so you can find the connections to fix before turning it on.

## Before enabling it

Most BMCs ship with self-signed certificates. Turning verification on before dealing with them stops
every power and boot operation on those machines, including the ones Workflows and Cluster API rely on.
Machines managed over IPMI or Intel AMT need those providers named in `preferredOrder` (or
`insecureTLS: true`), or Rufio stops reaching them.
For each BMC, either:

- set `insecureTLS: true` on its connection, saying that not verifying it is intended; or
- give it a certificate from a CA you control, and pass that CA with `--rufio-bmc-ca-file`.

The CA file has to be inside the Tinkerbell container: mount it with the chart's `volumes` and the
container's volume mounts, and point `bmcCaFile` at the mounted path.
