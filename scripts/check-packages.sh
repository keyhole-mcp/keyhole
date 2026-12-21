#!/bin/sh
# Check the Linux packages build-release.sh wrote in the cwd:
# check-packages.sh <version> <arch>
# Each .deb and .rpm must exist with a matching .sha256 file, carry the
# release version and no maintainer scripts, and install exactly
# /usr/bin/keyhole (byte-identical to the tarball's binary) and its docs,
# license and third-party licenses, and depend on the glibc version the
# binary needs.
# Needs objdump, rpm, rpm2cpio, cpio, and dpkg-deb or ar.
set -eu

[ $# -eq 2 ] || { echo "usage: $0 <version> <arch>" >&2; exit 2; }
version=$1 arch=$2
base=keyhole_${version}_linux_${arch}
# Debian and RPM spell a semver pre-release with a tilde, so it sorts
# before the release.
pkgversion=$(printf '%s' "$version" | tr '-' '~')

fail=0
err() { echo "check-packages: $*" >&2; fail=1; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum -c "$1" >/dev/null 2>&1
	else
		shasum -a 256 -c "$1" >/dev/null 2>&1
	fi
}

for f in "$base.tar.gz" "$base.deb" "$base.rpm"; do
	if [ ! -s "$f" ]; then
		err "missing $f"
	elif [ ! -s "$f.sha256" ]; then
		err "missing $f.sha256"
	elif ! sha256 "$f.sha256"; then
		err "$f.sha256 does not match $f"
	fi
done
[ "$fail" -eq 0 ] || exit 1

mkdir "$work/tar" "$work/deb" "$work/rpm"
tar -C "$work/tar" -xzf "$base.tar.gz"

# The tarball and both packages ship keyhole's license and the licenses of
# the third-party code built into it.
for f in keyhole README.md LICENSE THIRD_PARTY_LICENSES; do
	[ -s "$work/tar/$f" ] || err "tarball lacks $f"
done
grep -q 'Apache License' "$work/tar/LICENSE" 2>/dev/null || err "tarball LICENSE is not the Apache License"
grep -q '^Go standard library' "$work/tar/THIRD_PARTY_LICENSES" 2>/dev/null || err "tarball THIRD_PARTY_LICENSES lacks the Go standard library"
want_files=$(printf '%s\n' /usr/bin/keyhole /usr/share/doc/keyhole/README.md \
	/usr/share/doc/keyhole/LICENSE /usr/share/doc/keyhole/THIRD_PARTY_LICENSES | sort)
command -v objdump >/dev/null 2>&1 || { echo "check-packages: objdump not found (install binutils)" >&2; exit 1; }
glibc=$(objdump -T "$work/tar/keyhole" | grep -o 'GLIBC_[0-9.]*' | sed 's/^GLIBC_//' | sort -uV | tail -n 1)
[ -n "$glibc" ] || err "the binary links no glibc symbols; release packages need a CGO build"

# .deb
case $arch in
amd64) debarch=amd64 rpmarch=x86_64 ;;
arm64) debarch=arm64 rpmarch=aarch64 ;;
*) debarch=$arch rpmarch=$arch ;;
esac
if command -v dpkg-deb >/dev/null 2>&1; then
	dpkg-deb -e "$base.deb" "$work/deb/control"
	dpkg-deb -x "$base.deb" "$work/deb/root"
else
	(cd "$work/deb" && ar x "$OLDPWD/$base.deb")
	mkdir "$work/deb/control" "$work/deb/root"
	tar -C "$work/deb/control" -xf "$work/deb"/control.tar.*
	tar -C "$work/deb/root" -xf "$work/deb"/data.tar.*
fi
field() { sed -n "s/^$1: //p" "$work/deb/control/control"; }
[ "$(field Package)" = keyhole ] || err "deb Package = $(field Package)"
[ "$(field Version)" = "$pkgversion-1" ] || err "deb Version = $(field Version), want $pkgversion-1"
[ "$(field Architecture)" = "$debarch" ] || err "deb Architecture = $(field Architecture), want $debarch"
[ "$(field Depends)" = "libc6 (>= $glibc)" ] || err "deb Depends = $(field Depends), want libc6 (>= $glibc)"
for s in preinst postinst prerm postrm config triggers; do
	[ ! -e "$work/deb/control/$s" ] || err "deb has maintainer script $s"
done
got=$(cd "$work/deb/root" && find . -type f | sed 's/^\.//' | sort)
[ "$got" = "$want_files" ] || err "deb files:
$got
want:
$want_files"
cmp -s "$work/deb/root/usr/bin/keyhole" "$work/tar/keyhole" || err "deb /usr/bin/keyhole differs from the tarball's binary"
[ -x "$work/deb/root/usr/bin/keyhole" ] || err "deb /usr/bin/keyhole is not executable"

# .rpm
q() { rpm -qp --nosignature --qf "$1" "$base.rpm" 2>/dev/null; }
[ "$(q '%{NAME}')" = keyhole ] || err "rpm Name = $(q '%{NAME}')"
[ "$(q '%{VERSION}')" = "$pkgversion" ] || err "rpm Version = $(q '%{VERSION}'), want $pkgversion"
[ "$(q '%{RELEASE}')" = 1 ] || err "rpm Release = $(q '%{RELEASE}'), want 1"
[ "$(q '%{ARCH}')" = "$rpmarch" ] || err "rpm Arch = $(q '%{ARCH}'), want $rpmarch"
[ "$(q '%{LICENSE}')" = Apache-2.0 ] || err "rpm License = $(q '%{LICENSE}'), want Apache-2.0"
requires=$(rpm -qp --nosignature --requires "$base.rpm" 2>/dev/null | grep -v '^rpmlib(' || true)
[ "$requires" = "glibc >= $glibc" ] || err "rpm requires:
$requires
want: glibc >= $glibc"
scripts=$(rpm -qp --nosignature --scripts "$base.rpm" 2>/dev/null)
[ -z "$scripts" ] || err "rpm has scriptlets:
$scripts"
got=$(rpm -qp --nosignature --qf '[%{FILENAMES} %{FILEMODES:perms}\n]' "$base.rpm" 2>/dev/null | grep -v '^.* d' | cut -d' ' -f1 | sort)
[ "$got" = "$want_files" ] || err "rpm files:
$got
want:
$want_files"
(cd "$work/rpm" && rpm2cpio "$OLDPWD/$base.rpm" | cpio -idm --quiet)
cmp -s "$work/rpm/usr/bin/keyhole" "$work/tar/keyhole" || err "rpm /usr/bin/keyhole differs from the tarball's binary"
[ -x "$work/rpm/usr/bin/keyhole" ] || err "rpm /usr/bin/keyhole is not executable"

[ "$fail" -eq 0 ] || exit 1
echo "check-packages: $base.deb and $base.rpm ok"
