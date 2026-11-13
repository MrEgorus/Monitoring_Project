#!/bin/sh
set -eu

bootstrap_marker=/run/galera-bootstrap.once

if [ -f "$bootstrap_marker" ]; then
    rm "$bootstrap_marker"
    set -- "$@" --wsrep-new-cluster
fi

exec /usr/local/bin/docker-entrypoint.sh "$@"