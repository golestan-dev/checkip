# checkip

A small command-line tool that looks up IP addresses in local
[MMDB](https://maxmind.github.io/MaxMind-DB/) databases (ASN, country, ...)
and can report this machine's local and public addresses.

> Work in progress. Nothing is usable yet.

## Build

```sh
make build        # produces ./checkip
make check        # gofmt, go vet, go test
./checkip --version
```
