#!/bin/sh
# Generates a private CA and a server certificate for MQTT over TLS (8883)
# and HTTPS. Uses openssl from an Alpine container, so only Docker is needed.
#
#   sh deploy/gen-certs.sh [hostname-or-ip ...]
#
# Output in ./certs: ca.crt (give it to clients), server.crt, server.key.
# For production prefer a certificate from your organisation's CA or
# Let's Encrypt; this script is for labs and small installations.
set -eu
NAMES="${*:-localhost}"
SAN="DNS:localhost,DNS:broker,IP:127.0.0.1"
for n in $NAMES; do
  case "$n" in
    *[!0-9.]*) SAN="$SAN,DNS:$n" ;;
    *) SAN="$SAN,IP:$n" ;;
  esac
done
mkdir -p certs
docker run --rm -v "$(pwd)/certs:/certs" -e SAN="$SAN" alpine:3.20 sh -c '
  set -e
  apk add --no-cache openssl >/dev/null
  cd /certs
  openssl req -x509 -newkey rsa:3072 -nodes -days 3650 -subj "/CN=mqttmon local CA" \
    -keyout ca.key -out ca.crt 2>/dev/null
  openssl req -newkey rsa:2048 -nodes -subj "/CN=mqttmon" -keyout server.key -out server.csr 2>/dev/null
  printf "subjectAltName=%s\nextendedKeyUsage=serverAuth\n" "$SAN" > ext.cnf
  openssl x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 825 \
    -extfile ext.cnf -out server.crt 2>/dev/null
  rm -f server.csr ext.cnf ca.srl
  # The broker runs as uid 65532 inside the container.
  chown 65532:65532 server.key server.crt
  chmod 600 server.key ca.key
  chmod 644 server.crt ca.crt
'
echo "certs/ca.crt, certs/server.crt, certs/server.key created for: $SAN"
echo "Keep certs/ca.key secret (it can sign new certificates)."
