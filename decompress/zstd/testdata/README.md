# Zstd reference fixture

`reference.zst` was generated with the reference Zstandard CLI v1.6.0.

```sh
printf '%s\n' 'cfsread Zstandard interoperability fixture' | zstd -q -c > reference.zst
```
