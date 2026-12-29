# Local TLS fixtures

The upstream static test key and certificate were removed in 2026. No tracked test references these paths. If a local experiment needs a pair, create one in a temporary directory, e.g. with OpenSSL:

```sh
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost -addext subjectAltName=DNS:localhost -keyout tls.key -out tls.crt
```

Never deploy or commit a test key.
