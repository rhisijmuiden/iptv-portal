#!/usr/bin/env bash
# Tests the IPTV Portal appliance ISO in QEMU. Used by CI; needs qemu, xorriso,
# curl and sshpass, and KVM to finish in reasonable time.
#
#   scripts/test-iso.sh install iptv-portal-debian-13-amd64.iso
#       installs from the ISO (answering the disk question on the kernel
#       command line), boots the new system and checks the service, the
#       console logins and the one-time passwords
#   scripts/test-iso.sh confirm iptv-portal-debian-13-amd64.iso
#       starts the default install and checks that it stops to ask before
#       anything is written to the disk
#
# The installer runs on the serial console (console=ttyS0), so its screens
# end up in the log; the boot menu itself is skipped (-kernel/-initrd with
# the same command line as the menu's default entry).
set -euo pipefail

MODE="${1:?usage: $0 install|confirm ISO}"
ISO="$(realpath "${2:?missing ISO}")"
WORK="$(mktemp -d)"
LOG_DIR="${LOG_DIR:-$WORK}"
mkdir -p "$LOG_DIR"
QEMU_PID=""

cleanup() {
  [[ -n "$QEMU_PID" ]] && kill "$QEMU_PID" 2>/dev/null || true
  if [[ "${FAILED:-0}" -eq 1 ]]; then
    for f in "${LOG_DIR}"/*.log; do
      [[ -f "$f" ]] || continue
      echo "--- $(basename "$f") (last lines) ---"
      # Strip the terminal control sequences of the installer screens.
      sed 's/\x1b\[[0-9;?]*[A-Za-z]//g' "$f" | tr -s '\r\n' '\n' | tail -n 80
    done
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT

fail() {
  FAILED=1
  echo "FAIL: $*" >&2
  exit 1
}

# Plain text of a serial log, without control sequences.
plain() { sed 's/\x1b\[[0-9;?]*[A-Za-z]//g' "$1" | tr -d '\r'; }
# Whether a serial log contains a (extended) pattern. Goes through a file:
# grep -q in a pipe would end the pipe early, which pipefail counts as failure.
has() {
  plain "$1" >"${WORK}/plain.txt"
  grep -qE "$2" "${WORK}/plain.txt"
}

accel=(-machine accel=tcg)
if [[ -w /dev/kvm ]]; then
  accel=(-enable-kvm -cpu host)
else
  echo "warning: no KVM, this will be very slow" >&2
fi

xorriso -osirrox on -indev "$ISO" \
  -extract /install.amd/vmlinuz "${WORK}/vmlinuz" \
  -extract /install.amd/initrd.gz "${WORK}/initrd.gz" >/dev/null 2>&1 ||
  fail "the ISO has no /install.amd/vmlinuz and initrd.gz"
qemu-img create -q -f qcow2 "${WORK}/disk.qcow2" 8G

serial_console="console=ttyS0,115200n8"
default_args="auto=true priority=critical preseed/file=/cdrom/iptv-portal/auto.cfg"

installer() {
  local log="$1" append="$2"
  qemu-system-x86_64 "${accel[@]}" -m 2048 -smp 2 -no-reboot \
    -display none -monitor none -serial "file:${log}" \
    -cdrom "$ISO" -drive "file=${WORK}/disk.qcow2,if=virtio,format=qcow2" \
    -nic user,model=virtio-net-pci \
    -kernel "${WORK}/vmlinuz" -initrd "${WORK}/initrd.gz" -append "$append" &
  QEMU_PID=$!
}

if [[ "$MODE" == confirm ]]; then
  log="${LOG_DIR}/confirm.log"
  echo "==> Starting the default install, expecting the disk question"
  installer "$log" "${default_args} ${serial_console} --- ${serial_console}"
  for _ in $(seq 180); do
    has "$log" "Write the changes to disks" && break
    kill -0 "$QEMU_PID" 2>/dev/null || fail "the installer stopped before asking about the disk"
    sleep 5
  done
  has "$log" "Write the changes to disks" || fail "the installer did not ask before writing to the disk"
  # Nothing else may have been asked before it.
  if has "$log" "Choose a language|Select your location|Keymap to use|Hostname:|Root password|Full name for the new user"; then
    fail "the installer asked a question that should have been answered"
  fi
  echo "PASS: confirm (the installer stops at 'Write the changes to disks?')"
  exit 0
fi

[[ "$MODE" == install ]] || fail "unknown mode ${MODE}"

log="${LOG_DIR}/install.log"
echo "==> Installing from the ISO (takes a while)"
start=$SECONDS
installer "$log" "${default_args} partman/confirm=true partman/confirm_nooverwrite=true ${serial_console} --- ${serial_console}"
# -no-reboot: QEMU exits when the installer reboots at the end.
deadline=$((SECONDS + 60 * 45))
while kill -0 "$QEMU_PID" 2>/dev/null; do
  ((SECONDS < deadline)) || fail "the install did not finish within 45 minutes"
  sleep 10
done
wait "$QEMU_PID" || fail "QEMU failed during the install"
QEMU_PID=""
echo "    done in $(((SECONDS - start) / 60)) min"
if has "$log" "Execution of preseed command failed|Installation step failed|\[!!\]"; then
  fail "the installer reported an error"
fi

blog="${LOG_DIR}/boot.log"
echo "==> Booting the installed system"
qemu-system-x86_64 "${accel[@]}" -m 1024 -smp 2 \
  -display none -monitor none -serial "file:${blog}" \
  -drive "file=${WORK}/disk.qcow2,if=virtio,format=qcow2" \
  -nic user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:18080-:8080,hostfwd=tcp:127.0.0.1:18081-:80,hostfwd=tcp:127.0.0.1:10022-:22 &
QEMU_PID=$!

for _ in $(seq 90); do
  curl -fsS -o /dev/null http://127.0.0.1:18080/login 2>/dev/null && break
  kill -0 "$QEMU_PID" 2>/dev/null || fail "the installed system stopped"
  sleep 4
done
curl -fsS -o /dev/null http://127.0.0.1:18080/login || fail "admin panel not reachable on port 8080"
curl -fsS -o /dev/null http://127.0.0.1:18081/get.php || [[ $? -eq 22 ]] || fail "portal not listening on port 80"

echo "==> Checking the console banner"
for _ in $(seq 30); do
  has "$blog" "login:" && break
  sleep 2
done
banner="$(plain "$blog" | sed -n '/^IPTV Portal$/,/login:/p')"
echo "$banner"
grep -qE "Admin panel: +http://10\.0\.2\.15:8080/" <<<"$banner" || fail "the console does not show the admin panel address"
portal_password="$(sed -n '/^IPTV Portal$/,/^$/s/.*One-time password:  *//p' <<<"$banner" | head -n1)"
os_password="$(sed -n '/^Console and SSH login/,/^$/s/.*One-time password:  *//p' <<<"$banner" | head -n1)"
[[ -n "$portal_password" ]] || fail "the console does not show the IPTV Portal one-time password"
[[ -n "$os_password" ]] || fail "the console does not show the system one-time password"
grep -qE "Username: +iptv$" <<<"$banner" || fail "the console does not show the system username"

echo "==> Logging in to the admin panel with the one-time password"
jar="${WORK}/cookies"
code="$(curl -sS -o /dev/null -w '%{http_code}' -c "$jar" -b "$jar" \
  --data-urlencode username=admin --data-urlencode "password=${portal_password}" http://127.0.0.1:18080/login)"
[[ "$code" == 303 ]] || fail "login with the one-time password answered HTTP ${code}"
location="$(curl -sS -o /dev/null -w '%{redirect_url}' -b "$jar" http://127.0.0.1:18080/)"
[[ "$location" == */password ]] || fail "the one-time login is not sent to the password change (${location})"

echo "==> Logging in over SSH with the system one-time password"
ssh_out="$(sshpass -p "$os_password" ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
  -o PreferredAuthentications=password -o PubkeyAuthentication=no -p 10022 iptv@127.0.0.1 true 2>&1 </dev/null || true)"
echo "$ssh_out" | tail -n 5
grep -qiE "change your password|password has expired|Password change required" <<<"$ssh_out" ||
  fail "SSH with the one-time password did not ask for a new password"

echo "PASS: install"
