FROM haproxy:3.0-alpine

USER root
RUN apk add --no-cache mariadb-client

COPY --chmod=0755 check-galera.sh /usr/local/bin/check-galera.sh