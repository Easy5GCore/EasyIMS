-- Creates the EasyIMS management database and its account. The account
-- authenticates with unix_socket: only the OS user "easyims" can use it.
CREATE DATABASE IF NOT EXISTS easyims CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS 'easyims'@'localhost' IDENTIFIED VIA unix_socket;
GRANT ALL PRIVILEGES ON easyims.* TO 'easyims'@'localhost';
FLUSH PRIVILEGES;
