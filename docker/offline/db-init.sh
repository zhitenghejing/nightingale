#!/bin/sh
set -eu
psql -v ON_ERROR_STOP=1 --username postgres --dbname postgres <<SQL
CREATE ROLE n9e LOGIN PASSWORD '$APP_PASSWORD';
CREATE DATABASE n9e OWNER n9e;
SQL
