#!/usr/bin/env bash
# Appliance settings for a system installed from the IPTV Portal ISO. Runs
# inside the new system (in-target) after install.sh --template.
#
# The installer leaves the user "iptv" (sudo) with a locked password. This
# gives it a random one-time password that must be changed at the first
# login, and shows it on the console next to the IPTV Portal login until it
# has been changed.
set -euo pipefail

OS_USER="iptv"
STATE_DIR="/var/lib/iptv-portal-appliance"
ISSUE_FILE="${STATE_DIR}/console-login.issue"
# Sorts after IPTV Portal's own iptv-portal.issue.
ISSUE_LINK="/etc/issue.d/iptv-portal.os.issue"
CHECK="/usr/local/sbin/iptv-portal-os-login-check"

id "$OS_USER" >/dev/null 2>&1 || { echo "user ${OS_USER} is missing" >&2; exit 1; }

# 16 characters without look-alikes (0/O, 1/l/I).
password="$(tr -dc 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789' </dev/urandom | head -c 16 || true)"
[[ ${#password} -eq 16 ]] || { echo "could not generate a password" >&2; exit 1; }
echo "${OS_USER}:${password}" | chpasswd
# Expired: the first console or SSH login asks for a new password.
chage -d 0 "$OS_USER"

install -d -m 0700 "$STATE_DIR"
umask 077
cat >"$ISSUE_FILE" <<ISSUE
Console and SSH login (sudo)
  Username:           ${OS_USER}
  One-time password:  ${password}
  (you choose a new password at the first login)

ISSUE
install -d -m 0755 /etc/issue.d
ln -sfn "$ISSUE_FILE" "$ISSUE_LINK"
umask 022

# Removes the console login from the banner once the password has been
# changed (the last-change day in /etc/shadow is 0 while it is expired).
cat >"$CHECK" <<'SCRIPT'
#!/bin/sh
day="$(awk -F: '$1 == "iptv" { print $3 }' /etc/shadow)"
if [ -n "$day" ] && [ "$day" != 0 ]; then
  rm -f /etc/issue.d/iptv-portal.os.issue /var/lib/iptv-portal-appliance/console-login.issue
  systemctl disable --now iptv-portal-os-login.path >/dev/null 2>&1 || true
fi
SCRIPT
chmod 0755 "$CHECK"

cat >/etc/systemd/system/iptv-portal-os-login.service <<UNIT
[Unit]
Description=Hide the one-time console login of the IPTV Portal appliance once changed
ConditionPathExists=${ISSUE_FILE}

[Service]
Type=oneshot
ExecStart=${CHECK}

[Install]
WantedBy=multi-user.target
UNIT
cat >/etc/systemd/system/iptv-portal-os-login.path <<UNIT
[Unit]
Description=Watch for the first password change of the IPTV Portal appliance user
ConditionPathExists=${ISSUE_FILE}

[Path]
PathChanged=/etc/shadow
Unit=iptv-portal-os-login.service

[Install]
WantedBy=multi-user.target
UNIT
systemctl enable --quiet iptv-portal-os-login.service iptv-portal-os-login.path

# The console shows the IPTV Portal login from the very first boot: the admin
# is created before the login prompts start.
install -d -m 0755 /etc/systemd/system/iptv-portal-first-boot.service.d
cat >/etc/systemd/system/iptv-portal-first-boot.service.d/appliance.conf <<'UNIT'
[Unit]
Before=systemd-user-sessions.service
UNIT

# Automatic security updates.
cat >/etc/apt/apt.conf.d/20auto-upgrades <<'APT'
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
APT

echo "appliance setup done"
