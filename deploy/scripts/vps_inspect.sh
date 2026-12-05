#!/usr/bin/env bash
# READ-ONLY inspection of a VPS before the Phase 5 development deployment.
# It changes nothing: no installs, no writes outside stdout, no service
# restarts. Run it on the VPS and send back the output:
#
#   sudo bash vps_inspect.sh 2>&1 | tee ~/arena_inspect.txt
#
# sudo is needed only to see which process owns each listening port and the
# firewall rules; without it those sections are partial.
# It prints no secrets: environment files, keys and database contents are not
# read. Container listings show names, images, ports and status only.

section() { printf '\n===== %s =====\n' "$1"; }
have() { command -v "$1" >/dev/null 2>&1; }

section "host"
date -u +"%Y-%m-%dT%H:%M:%SZ"
hostnamectl 2>/dev/null | grep -E "Operating System|Kernel|Architecture|Virtualization" || uname -a
cat /etc/os-release 2>/dev/null | grep -E '^(PRETTY_NAME|VERSION_ID)='
uptime

section "cpu"
nproc
grep -m1 "model name" /proc/cpuinfo
cat /proc/loadavg

section "memory"
free -m
swapon --show 2>/dev/null

section "disk"
df -hT -x tmpfs -x devtmpfs -x squashfs -x overlay 2>/dev/null
have docker && docker system df 2>/dev/null

section "listening ports (tcp/udp)"
if have ss; then ss -tulpnH 2>/dev/null | awk '{print $1, $5, $7}' | sort -k2 -u; else netstat -tulpn 2>/dev/null; fi

section "ports Phase 5 would use"
for p in 80 443 7349 7350 7351 5432; do
	if ss -tlnH "sport = :$p" 2>/dev/null | grep -q .; then
		echo "port $p: IN USE -> $(ss -tlpnH "sport = :$p" 2>/dev/null | sed -n 's/.*users:((\("[^"]*"\).*/\1/p' | head -1)"
	else
		echo "port $p: free"
	fi
done

section "web servers / proxies"
for s in nginx apache2 httpd caddy traefik haproxy lighttpd; do
	if have systemctl && systemctl list-unit-files 2>/dev/null | grep -q "^$s\.service"; then
		echo "$s: unit present, $(systemctl is-active "$s" 2>/dev/null), $(systemctl is-enabled "$s" 2>/dev/null)"
	fi
done
if have nginx; then
	echo "-- nginx listen/server_name (no file contents beyond these lines):"
	nginx -T 2>/dev/null | grep -E '^\s*(listen|server_name)\s' | sed 's/^\s*//' | sort | uniq -c
fi
if have apache2ctl; then apache2ctl -S 2>/dev/null | head -30; fi
ls /etc/caddy/Caddyfile 2>/dev/null && grep -vE '^\s*(#|$)' /etc/caddy/Caddyfile 2>/dev/null | grep -E '^\S' | head -20

section "docker"
if have docker; then
	docker version --format 'engine {{.Server.Version}}' 2>/dev/null
	docker compose version 2>/dev/null
	echo "-- containers:"
	docker ps -a --format '{{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}' 2>/dev/null
	echo "-- compose projects:"
	docker compose ls -a 2>/dev/null
	echo "-- networks:"
	docker network ls --format '{{.Name}}\t{{.Driver}}' 2>/dev/null
	echo "-- volumes named like pacman/arena/nakama/postgres:"
	docker volume ls --format '{{.Name}}' 2>/dev/null | grep -Ei 'pacman|arena|nakama|postg' || echo "(none)"
	echo "-- per-container memory use:"
	docker stats --no-stream --format '{{.Name}}\t{{.MemUsage}}\t{{.CPUPerc}}' 2>/dev/null
else
	echo "docker: not installed"
fi

section "other databases / runtimes"
for s in postgresql mysql mariadb redis-server mongod; do
	if have systemctl && systemctl list-unit-files 2>/dev/null | grep -q "^$s"; then
		echo "$s: $(systemctl is-active "$s" 2>/dev/null)"
	fi
done
have go && go version
have git && git --version

section "firewall"
have ufw && ufw status verbose 2>/dev/null
if have nft; then echo "-- nftables tables:"; nft list tables 2>/dev/null; fi
if have iptables; then echo "-- iptables INPUT policy and rule count:"; iptables -S INPUT 2>/dev/null | head -25; fi

section "systemd services running"
have systemctl && systemctl list-units --type=service --state=running --no-legend --plain 2>/dev/null | awk '{print $1}'

section "existing checkouts"
ls -d ~/pacman-backend /opt/pacman-backend /srv/pacman-backend 2>/dev/null || echo "(no pacman-backend checkout in the usual places)"

section "done"
echo "read-only inspection finished; nothing was changed"
