CREATE DATABASE IF NOT EXISTS `uptime_kuma`
  CHARACTER SET utf8mb4
  COLLATE utf8mb4_unicode_ci;

CREATE USER IF NOT EXISTS 'kuma_user'@'%'
  IDENTIFIED BY 'kuma_secure_password';
CREATE USER IF NOT EXISTS 'galera_healthcheck'@'localhost'
  IDENTIFIED BY 'galera_secure_password';
CREATE USER IF NOT EXISTS 'galera_healthcheck'@'%'
  IDENTIFIED BY 'galera_secure_password';

GRANT ALL PRIVILEGES ON `uptime_kuma`.* TO 'kuma_user'@'%';

CREATE USER IF NOT EXISTS 'exporter'@'%' IDENTIFIED BY 'exporter_secure_password';
GRANT PROCESS, REPLICATION CLIENT, SELECT ON *.* TO 'exporter'@'%';

FLUSH PRIVILEGES;
