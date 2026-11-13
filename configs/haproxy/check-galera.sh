#!/bin/sh
set -eu

server_address=$3
server_port=$4

result=$(timeout 2 mariadb \
  --defaults-extra-file=/etc/galera-healthcheck.cnf \
  --protocol=TCP \
  --host="$server_address" \
  --port="$server_port" \
  --connect-timeout=2 \
  --batch --skip-column-names \
  --execute="
    SELECT COUNT(*) = 3
    FROM information_schema.GLOBAL_STATUS
    WHERE
      (VARIABLE_NAME = 'WSREP_CLUSTER_STATUS'
       AND VARIABLE_VALUE = 'Primary')
      OR
      (VARIABLE_NAME = 'WSREP_LOCAL_STATE_COMMENT'
       AND VARIABLE_VALUE = 'Synced')
      OR
      (VARIABLE_NAME = 'WSREP_READY'
       AND VARIABLE_VALUE = 'ON');
  ")

[ "$result" = "1" ]