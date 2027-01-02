# W3E — Independent closeout (public derivative)

`R7D_W3E_INDEPENDENT_CLOSEOUT_PASS`. W3E independently reviewed the original W3D compile failure and W3D-R1 receipts. It checked the pinned Linux image/platform, read-only mounts and no-network setup, exact retry selector, compile-only gate, zero targeted exit, 15 top-level passes, empty stderr, and the one-import deletion. It did not reclassify the W3D failure or represent the retry as a second implementation.

Across the nine historical checksum manifests W3E verified 131/131 entries with no missing, unexpected or mismatched entries. W2C-R1 used a separate recovery manifest: five external references matched their recovery metadata, but no original W2B checksums were available. The historical manifest result does not imply byte identity for these published Markdown derivatives.

| Rejection layer | Cases | Windows W3C | Linux W3D-R1 |
|---|---:|---|---|
| Config Envelope via public resolver | 7 | Not run | 7 passed |
| Entry/protocol/URL/token/required value/body via entry resolver | 20 | 20 passed | 20 passed |
| Inherited endpoint and token overrides via public resolver | 2 | 2 passed | 2 passed |

Each accepted rejection required the exact expected diagnostic and a zero endpoint. Separate double-prefix controls established that matching a substring in a fixture path would not pass. These counts are case-level and distinct from the top-level test count. The tests and [run configuration](reproduction.md) provide the case inputs and selectors; the final scope is in the [W3F closure record](final-closure-record.md).
