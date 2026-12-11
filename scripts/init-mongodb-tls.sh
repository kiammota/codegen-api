#!/bin/sh
set -eu

TLS_DIR=/tls

if [ -s "$TLS_DIR/ca.pem" ] && [ -s "$TLS_DIR/mongodb.pem" ]; then
    echo "MongoDB TLS material already exists"
    exit 0
fi

apk add --no-cache openssl >/dev/null
umask 077
mkdir -p "$TLS_DIR"
rm -f "$TLS_DIR/ca.key" "$TLS_DIR/ca.pem" "$TLS_DIR/ca.srl" \
    "$TLS_DIR/mongodb.key" "$TLS_DIR/mongodb.csr" "$TLS_DIR/mongodb.crt" \
    "$TLS_DIR/mongodb.ext" "$TLS_DIR/mongodb.pem"

openssl req -x509 -newkey rsa:4096 -sha256 -days 3650 -nodes \
    -keyout "$TLS_DIR/ca.key" \
    -out "$TLS_DIR/ca.pem" \
    -subj "/CN=Codegen MongoDB CA" \
    -addext "basicConstraints=critical,CA:TRUE" \
    -addext "keyUsage=critical,keyCertSign,cRLSign" \
    -addext "subjectKeyIdentifier=hash"

openssl req -new -newkey rsa:2048 -nodes \
    -keyout "$TLS_DIR/mongodb.key" \
    -out "$TLS_DIR/mongodb.csr" \
    -subj "/CN=mongodb"

cat > "$TLS_DIR/mongodb.ext" <<'EXT'
subjectAltName = DNS:mongodb
extendedKeyUsage = serverAuth
keyUsage = digitalSignature,keyEncipherment
EXT

openssl x509 -req -in "$TLS_DIR/mongodb.csr" \
    -CA "$TLS_DIR/ca.pem" \
    -CAkey "$TLS_DIR/ca.key" \
    -CAcreateserial \
    -out "$TLS_DIR/mongodb.crt" \
    -days 825 \
    -sha256 \
    -extfile "$TLS_DIR/mongodb.ext"

cat "$TLS_DIR/mongodb.crt" "$TLS_DIR/mongodb.key" > "$TLS_DIR/mongodb.pem"
chown 999:999 "$TLS_DIR/mongodb.pem"
chmod 400 "$TLS_DIR/mongodb.pem"
chmod 644 "$TLS_DIR/ca.pem"
chmod 600 "$TLS_DIR/ca.key" "$TLS_DIR/mongodb.key"
chmod 644 "$TLS_DIR/mongodb.crt" "$TLS_DIR/mongodb.csr" "$TLS_DIR/mongodb.ext" "$TLS_DIR/ca.srl"
rm -f "$TLS_DIR/mongodb.key" "$TLS_DIR/mongodb.csr" "$TLS_DIR/mongodb.crt" "$TLS_DIR/mongodb.ext" "$TLS_DIR/ca.srl"

echo "MongoDB TLS certificate and private CA created in the Docker volume"
