#!/bin/sh
# Runs at the end of the Debian install (preseed/late_command) in the
# installer environment; the new system is mounted on /target.
set -e
SRC=/cdrom/iptv-portal
LOG=/target/var/log/iptv-portal-appliance.log

cp "$SRC/install.sh" "$SRC/appliance-setup.sh" /target/tmp/
cp "$SRC/iptv-portal_linux_amd64.tar.gz" /target/tmp/iptv-portal.tar.gz
{
  echo "== install.sh --template"
  in-target bash /tmp/install.sh --archive /tmp/iptv-portal.tar.gz --template
  echo "== appliance-setup.sh"
  in-target bash /tmp/appliance-setup.sh
} >>"$LOG" 2>&1
rm -f /target/tmp/install.sh /target/tmp/appliance-setup.sh /target/tmp/iptv-portal.tar.gz
