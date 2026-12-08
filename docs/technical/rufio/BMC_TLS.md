# BMC TLS certificate verification

bmclib, which Rufio talks to BMCs through, does not verify TLS certificates unless asked, and Rufio
did not ask. So a connection that did not say `insecureTLS: true` (v1alpha1) was no safer than one
that did: Rufio would talk to anything that answered on the BMC's address.

## How a connection decides

A `v1alpha2` connection (`Hardware.spec.bmc`, or the `connection` of a bmc Job) says whether its BMC's
certificate is verified in `tls`; a `v1alpha1` Machine says it with `insecureTLS`, which is
`tls.verificationDisabled`:

| `tls`                                                     | Verified                                                     |
| --------------------------------------------------------- | ------------------------------------------------------------ |
| unset (a v1alpha1 `insecureTLS: false` or unset)          | as `--rufio-verify-bmc-tls` says; off by default             |
| `verificationDisabled: true` (`insecureTLS: true`)        | never                                                        |
| `verificationDisabled: false`                             | always, whatever the flag says                               |
| `caBundleConfigMapRef` and `verificationDisabled` unset   | always: naming a CA bundle means to verify against it        |

Upstream's unset `tls` verifies; the fork's follows the flag, so that BMCs with self-signed
certificates keep working through the migration to the new `v1alpha2` shape.

`caBundleConfigMapRef` names the key of a ConfigMap, in the namespace of the object that holds the
connection, with PEM-encoded CA certificates. They are added to the CAs below, not used instead of
them. It cannot be set together with `verificationDisabled: true`.

## Turning verification on

| Flag | Helm value (`deployment.envs.rufio`) | Meaning |
| --- | --- | --- |
| `--rufio-verify-bmc-tls` | `verifyBmcTls` | verify the certificate of every BMC whose connection does not set `tls.verificationDisabled` or name a `tls.caBundleConfigMapRef` |
| `--rufio-bmc-ca-file` | `bmcCaFile` | PEM file of certificate authorities BMC certificates may chain to, in addition to the system ones |

With verification on:

- a connection with `tls.verificationDisabled: true` is not verified, as before;
- every other HTTPS connection (Redfish, vendor APIs) must present a certificate that chains to the
  system CAs, the CA file or the connection's CA bundle, and whose name matches the address in the
  connection;
- the IPMI and Intel AMT providers are not used for a verified connection unless its
  `providerSelection` names them. IPMI has no TLS, and the AMT library accepts any
  certificate, so without this a BMC whose certificate fails verification would quietly be reached
  over IPMI or AMT instead. Naming them in `providerSelection` is choosing them knowingly;
- Intel AMT is also used, without being named, when its connection pins the device certificate with
  `providerOptions.intelAMT.pinnedCertSHA256` (hex SHA-256 of the DER certificate, colons allowed;
  which requires `hostScheme: https`: the pin is only checked on a TLS connection, so the API rejects a pin with any other scheme, and Rufio treats such a connection as unpinned and drops the AMT driver under verification). AMT's certificate is self-signed, so the pin is what authenticates the
  device: the connection fails unless the device presents exactly that certificate. The pin is applied
  whether or not verification is on, and `tls.verificationDisabled: true` does not turn it off. Read the
  fingerprint of a device you trust with, for example,
  `openssl s_client -connect host:16993 </dev/null | openssl x509 -noout -fingerprint -sha256`.

Rufio refuses to start when the CA file cannot be read or holds no certificate.

While verification is off, Rufio logs once per BMC host that its certificate is not verified although
its connection does not say so with `tls`, so you can find the connections to fix before turning it on.

## Before enabling it

Most BMCs ship with self-signed certificates. Turning verification on before dealing with them stops
every power and boot operation on those machines, including the ones Workflows and Cluster API rely on.
Machines managed over IPMI need that provider named in `providerSelection` (or
`tls.verificationDisabled: true`), and Intel AMT machines need it named, a pinned certificate, or
`tls.verificationDisabled: true`, or Rufio stops reaching them.
For each BMC, either:

- set `tls.verificationDisabled: true` on its connection (a v1alpha1 Machine: `insecureTLS: true`),
  saying that not verifying it is intended; or
- give it a certificate from a CA you control, and pass that CA with `--rufio-bmc-ca-file`, or per
  connection with `tls.caBundleConfigMapRef`.

The CA file has to be inside the Tinkerbell container: mount it with the chart's `volumes` and the
container's volume mounts, and point `bmcCaFile` at the mounted path.
