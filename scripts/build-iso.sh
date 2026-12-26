#!/usr/bin/env bash
# Builds the IPTV Portal appliance ISO: the official Debian 13 netinst ISO
# with its own boot menu, installer answers (iso/preseed-*.cfg) and IPTV
# Portal on it. Installing from it gives a Debian 13 system with IPTV Portal
# running; the first boot creates the admin with a one-time password and the
# console shows both logins (see docs/installation.md).
#
#   scripts/build-iso.sh iptv-portal_linux_amd64.tar.gz iptv-portal-debian-13-amd64.iso
#
# Needs curl, gpg, xorriso and sha512sum. The Debian ISO is checked against
# SHA512SUMS, and SHA512SUMS against the Debian CD signing key. Set
# DEBIAN_ISO to a local netinst ISO to skip the download (it is still
# checked against SHA512SUMS unless SKIP_VERIFY=1 is set too).
set -euo pipefail

[[ $# -eq 2 ]] || {
  echo "usage: $0 IPTV_PORTAL_ARCHIVE OUTPUT.iso" >&2
  exit 2
}
ARCHIVE="$(realpath "$1")"
OUTPUT="$(realpath -m "$2")"
REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ISO_DIR="${REPO_DIR}/iso"
CD_URL="${DEBIAN_CD_URL:-https://cdimage.debian.org/debian-cd/current/amd64/iso-cd}"
# Debian CD signing key (https://www.debian.org/CD/verify).
CD_KEY="${DEBIAN_CD_KEY:-DF9B9C49EAA9298432589D76DA87E80D6294BE9B}"
KEYSERVER="${KEYSERVER:-hkps://keyserver.ubuntu.com}"

for tool in curl gpg xorriso sha512sum; do
  command -v "$tool" >/dev/null || { echo "missing tool: ${tool}" >&2; exit 1; }
done
[[ -f "$ARCHIVE" ]] || { echo "archive not found: ${ARCHIVE}" >&2; exit 1; }

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

verify_sums() {
  echo "==> Checking SHA512SUMS against the Debian CD signing key"
  curl -fsSL -o "${WORK}/SHA512SUMS.sign" "${CD_URL}/SHA512SUMS.sign"
  export GNUPGHOME="${WORK}/gnupg"
  install -d -m 0700 "$GNUPGHOME"
  gpg --batch --quiet --keyserver "$KEYSERVER" --recv-keys "$CD_KEY"
  # Only a good signature made by exactly this key counts.
  local status
  status="$(gpg --batch --status-fd 1 --verify "${WORK}/SHA512SUMS.sign" "${WORK}/SHA512SUMS" 2>/dev/null || true)"
  if grep -qE "^\[GNUPG:\] (REVKEYSIG|EXPKEYSIG|ERRSIG|BADSIG|KEYREVOKED)" <<<"$status"; then
    echo "the signature of SHA512SUMS is bad, or its key is revoked or expired" >&2
    exit 1
  fi
  grep -q "^\[GNUPG:\] VALIDSIG ${CD_KEY} " <<<"$status" ||
    { echo "SHA512SUMS is not signed by the Debian CD signing key" >&2; exit 1; }
}

if [[ -n "${DEBIAN_ISO:-}" && "${SKIP_VERIFY:-0}" == 1 ]]; then
  base="$(realpath "$DEBIAN_ISO")"
  iso_name="$(basename "$base")"
else
  echo "==> Looking up the current Debian netinst ISO"
  curl -fsSL -o "${WORK}/SHA512SUMS" "${CD_URL}/SHA512SUMS"
  iso_name="$(awk '$2 ~ /^debian-[0-9.]+-amd64-netinst\.iso$/ { print $2 }' "${WORK}/SHA512SUMS" | sort -V | tail -n1)"
  [[ -n "$iso_name" ]] || { echo "no netinst ISO in ${CD_URL}/SHA512SUMS" >&2; exit 1; }
  [[ "${SKIP_VERIFY:-0}" == 1 ]] || verify_sums
  base="${DEBIAN_ISO:-${WORK}/${iso_name}}"
  if [[ -z "${DEBIAN_ISO:-}" ]]; then
    echo "==> Downloading ${iso_name}"
    curl -fsSL -o "$base" "${CD_URL}/${iso_name}"
  fi
  if [[ "${SKIP_VERIFY:-0}" != 1 ]]; then
    want="$(awk -v n="$iso_name" '$2 == n { print $1 }' "${WORK}/SHA512SUMS")"
    echo "${want}  ${base}" | sha512sum -c --quiet - ||
      { echo "checksum of ${base} does not match ${iso_name}" >&2; exit 1; }
  fi
fi
[[ "$iso_name" == debian-13.* ]] || { echo "expected a Debian 13 ISO, found ${iso_name}" >&2; exit 1; }

echo "==> Preparing the files for the ISO"
STAGE="${WORK}/stage"
install -d "${STAGE}/iptv-portal" "${STAGE}/isolinux" "${STAGE}/boot/grub/iptv-portal"
cat "${ISO_DIR}/preseed-common.cfg" "${ISO_DIR}/preseed-auto-disk.cfg" >"${STAGE}/iptv-portal/auto.cfg"
cp "${ISO_DIR}/preseed-common.cfg" "${STAGE}/iptv-portal/advanced.cfg"
install -m 0755 "${ISO_DIR}/late-command.sh" "${ISO_DIR}/appliance-setup.sh" "${REPO_DIR}/install.sh" "${STAGE}/iptv-portal/"
install -m 0644 "$ARCHIVE" "${STAGE}/iptv-portal/iptv-portal_linux_amd64.tar.gz"
cp "${REPO_DIR}/LICENSE" "${STAGE}/iptv-portal/LICENSE"
install -m 0644 "${ISO_DIR}/isolinux.cfg" "${STAGE}/isolinux/isolinux.cfg"
install -m 0644 "${ISO_DIR}/theme/splash.png" "${STAGE}/isolinux/iptv-splash.png"
install -m 0644 "${ISO_DIR}/grub.cfg" "${STAGE}/boot/grub/grub.cfg"
install -m 0644 "${ISO_DIR}/theme/"* "${STAGE}/boot/grub/iptv-portal/"
version="$(tar -xzOf "$ARCHIVE" iptv-portal >"${WORK}/iptv-portal" && chmod +x "${WORK}/iptv-portal" && "${WORK}/iptv-portal" version 2>/dev/null || echo unknown)"
debian_version="${iso_name#debian-}"
debian_version="${debian_version%%-*}"
printf 'IPTV Portal %s appliance (Debian %s amd64)\n' "$version" "$debian_version" >"${STAGE}/iptv-portal/VERSION"

# The installer's integrity check (and the ISO's own lists) cover every file:
# update the checksum lists for what changes.
for list in md5sum.txt sha256sum.txt; do
  case "$list" in
  md5sum.txt) sum=md5sum ;;
  sha256sum.txt) sum=sha256sum ;;
  esac
  if xorriso -osirrox on -indev "$base" -extract "/${list}" "${WORK}/${list}" 2>/dev/null; then
    chmod u+w "${WORK}/${list}"
    (cd "$STAGE" && find . -type f ! -name "$list" | sort | xargs "$sum") >"${WORK}/new-sums"
    awk 'NR == FNR { new[$2] = $0; next } ($2 in new) { print new[$2]; delete new[$2]; next } { print }
      END { for (f in new) print new[f] }' "${WORK}/new-sums" "${WORK}/${list}" >"${STAGE}/${list}"
  fi
done

echo "==> Writing ${OUTPUT}"
rm -f "$OUTPUT"
# replay keeps Debian's BIOS (isolinux, hybrid MBR) and UEFI (El Torito EFI
# image, GPT) boot setup, so the ISO boots from DVD and from a USB stick.
xorriso -indev "$base" -outdev "$OUTPUT" \
  -volid "IPTV_PORTAL_${debian_version//./_}" \
  -map "$STAGE" / \
  -boot_image any replay >"${WORK}/xorriso.log" 2>&1 ||
  { cat "${WORK}/xorriso.log" >&2; echo "xorriso could not write ${OUTPUT}" >&2; exit 1; }
grep -E 'WARNING|FAILURE|SORRY' "${WORK}/xorriso.log" || true
xorriso -indev "$OUTPUT" -report_el_torito plain 2>/dev/null | grep -E 'El Torito boot img|^El Torito' || true
ls -lh "$OUTPUT"
