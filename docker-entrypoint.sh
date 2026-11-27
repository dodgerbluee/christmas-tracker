#!/bin/sh
set -eu

if [ "$(id -u)" = 0 ]; then
    app_user=10001:10001
    mkdir -p /data
    if ! gosu "$app_user" test -w /data || ! gosu "$app_user" test -x /data; then
        chown -h "$app_user" /data
    fi
    for file in /data/christmas.db /data/christmas.db-journal /data/christmas.db-wal /data/christmas.db-shm; do
        if [ ! -L "$file" ] && [ -f "$file" ] &&
            { ! gosu "$app_user" test -r "$file" || ! gosu "$app_user" test -w "$file"; }; then
            chown -h "$app_user" "$file"
        fi
    done
    exec gosu "$app_user" /usr/local/bin/christmas "$@"
fi

exec /usr/local/bin/christmas "$@"
