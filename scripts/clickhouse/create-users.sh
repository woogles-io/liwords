#!/usr/bin/env bash
# Creates (or re-syncs) the API's two ClickHouse users on clickhouse.woogles.io.
#
# Their passwords live in SSM, next to the API's other secrets:
#   /liwords/prod/secrets/clickhouse-writer-password
#   /liwords/prod/secrets/clickhouse-reader-password
# A missing one is generated; an existing one is reused. Only SHA-256 hashes
# reach the box (users.d/woogles.xml, which ClickHouse reloads by itself).
#
# Needs: AWS credentials that can write SSM, ssh access to woogles-clickhouse
# (the tunnel), openssl and curl. Prints no passwords.
set -euo pipefail
export AWS_PROFILE=${AWS_PROFILE:-woogles-prod} AWS_REGION=${AWS_REGION:-us-east-2}
SECRETS=/liwords/prod/secrets
HOST=${HOST:-woogles-clickhouse}
URL=${URL:-http://clickhouse.woogles.io:8123/}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
chmod 700 "$tmp"

declare -A hash
for u in writer reader; do
	name=$SECRETS/clickhouse-$u-password
	if ! aws ssm get-parameter --name "$name" --with-decryption \
		--query Parameter.Value --output text >"$tmp/$u" 2>/dev/null; then
		openssl rand -base64 33 | tr -d '/+=\n' >"$tmp/$u"
		aws ssm put-parameter --name "$name" --type SecureString \
			--description "ClickHouse liwords_$u (clickhouse.woogles.io)" \
			--value "file://$tmp/$u" >/dev/null
		echo "created $name"
	else
		tr -d '\n' <"$tmp/$u" >"$tmp/$u.x" && mv "$tmp/$u.x" "$tmp/$u"
		echo "reusing $name"
	fi
	hash[$u]=$(sha256sum <"$tmp/$u" | cut -d' ' -f1)
done

ssh -o LogLevel=ERROR "$HOST" "sudo tee /etc/clickhouse-server/users.d/woogles.xml >/dev/null && \
	sudo chown clickhouse:clickhouse /etc/clickhouse-server/users.d/woogles.xml && \
	sudo chmod 400 /etc/clickhouse-server/users.d/woogles.xml" <<EOF
<!-- Written by scripts/clickhouse/create-users.sh. Passwords are in SSM under $SECRETS. -->
<clickhouse>
    <profiles>
        <!-- The exporter, the backfill, the rerate loader and the migrations. -->
        <liwords_writer>
            <async_insert>1</async_insert>
            <wait_for_async_insert>1</wait_for_async_insert>
            <max_memory_usage>1500000000</max_memory_usage>
        </liwords_writer>
        <!-- The API's reads: a slow or huge query fails instead of hurting the box. -->
        <liwords_reader>
            <readonly>1</readonly>
            <max_execution_time>2</max_execution_time>
            <max_memory_usage>300000000</max_memory_usage>
            <!-- All of the reader's queries together, to leave room for the writer's. -->
            <max_memory_usage_for_user>1000000000</max_memory_usage_for_user>
            <max_result_rows>100000</max_result_rows>
        </liwords_reader>
    </profiles>
    <users>
        <liwords_writer>
            <password_sha256_hex>${hash[writer]}</password_sha256_hex>
            <networks>
                <ip>10.0.0.0/16</ip>
                <ip>10.19.88.0/24</ip>
            </networks>
            <profile>liwords_writer</profile>
            <grants>
                <query>GRANT SELECT, INSERT, CREATE TABLE, ALTER, DROP TABLE, TRUNCATE, OPTIMIZE, SHOW ON woogles.*</query>
            </grants>
        </liwords_writer>
        <liwords_reader>
            <password_sha256_hex>${hash[reader]}</password_sha256_hex>
            <networks>
                <ip>10.0.0.0/16</ip>
                <ip>10.19.88.0/24</ip>
            </networks>
            <profile>liwords_reader</profile>
            <grants>
                <query>GRANT SELECT, SHOW ON woogles.*</query>
            </grants>
        </liwords_reader>
    </users>
</clickhouse>
EOF

# ClickHouse rereads users.d within a few seconds.
for u in writer reader; do
	for i in $(seq 1 15); do
		who=$(curl -s -m 5 -H "X-ClickHouse-User: liwords_$u" -H "X-ClickHouse-Key: $(cat "$tmp/$u")" \
			--data-binary "SELECT currentUser()" "$URL" || true)
		[ "$who" = "liwords_$u" ] && break
		sleep 2
	done
	echo "liwords_$u: ${who:-no answer}"
done
# The reader can't write.
curl -s -m 5 -H "X-ClickHouse-User: liwords_reader" -H "X-ClickHouse-Key: $(cat "$tmp/reader")" \
	--data-binary "CREATE TABLE woogles.zz_probe (x UInt8) ENGINE = Memory" "$URL" | grep -o "Code: [0-9]*" || true
