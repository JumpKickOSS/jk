#!/bin/sh
echo "starting on ${APP_PORT}"
exec app --db "$DB_URL" --port "$APP_PORT"
