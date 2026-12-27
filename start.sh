#!/bin/sh
set -eu
cd "$(dirname "$0")"
umask 077
case "${1:-demo}" in
demo) exec ./radar investigate -db demo.sqlite -profile demo-profil.json -port 8788 demo.json;;
hamta) ./radar investigate -feeds config.json > rapport.json.tmp && mv rapport.json.tmp rapport.json;;
visa) exec ./radar investigate -port 8788;;
*) echo "Välj demo, hamta eller visa" >&2; exit 1;;
esac
