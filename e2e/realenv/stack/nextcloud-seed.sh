#!/bin/bash
# Fills one Nextcloud account for the import stage (e2e/realenv/run.sh): run
# as www-data inside the Nextcloud container. The files are written into the
# data directory and scanned, which is minutes faster than uploading them.
#
#   nextcloud-seed.sh <user> <password> <manifest file>
set -euo pipefail
user=$1 password=$2 manifest=$3
cd /var/www/html
OC_PASS=$password php occ user:add --password-from-env "$user" >/dev/null
# The skeleton files a first sign-in would add are not ours to count.
php occ config:system:set skeletondirectory --value='' >/dev/null
php occ config:system:set templatedirectory --value='' >/dev/null
root=/var/www/html/data/$user/files
mkdir -p "$root"

mkdir -p "$root/Many"
for d in $(seq 1 30); do
  mkdir -p "$root/Many/folder $d"
  for f in $(seq 1 100); do printf 'file %s of folder %s\n' "$f" "$d" > "$root/Many/folder $d/file-$f.txt"; done
done

n="$root/Names"
mkdir -p "$n/Şubat Ödeme Çizelgesi/İğne ılık"
i=0
for name in 'ĞÜŞİÖÇ ğüşıöç.txt' 'a+b.txt' '100% done.txt' '%41 is not A.txt' 'C# & co; [x] {y}.txt' "it's here.txt" \
  'question?.txt' 'say "hi".txt' 'photo 📷.txt' 'two  spaces.txt' 'résumé 日本語 العربية.txt' '.hidden' 'comma, colon: star*.txt' 'plus+and%2Bescaped.txt'; do
  i=$((i + 1))
  printf 'name %s\n' "$i" > "$n/$name"
done
printf 'deep\n' > "$n/Şubat Ödeme Çizelgesi/İğne ılık/ödeme.txt"
: > "$n/empty file.txt"
mkdir -p "$root/Empty folder/and one inside"
mkdir -p "$root/Large"
head -c 209715200 /dev/urandom > "$root/Large/video.bin"
mkdir -p "$root/Broken"
printf 'readable\n' > "$root/Broken/fine.txt"
printf 'not for the web server\n' > "$root/Broken/unreadable.txt"

find "$root" -type f -exec touch -d '2019-05-04 03:02:01 UTC' {} +
php occ files:scan "$user" >/dev/null
# Nextcloud still lists it, and fails when it is asked for it.
rm "$root/Broken/unreadable.txt"

cd "$root"
{ find . -type d ! -name . -printf 'd - - %P\n'; find . -type f -printf '%P\0' | while IFS= read -r -d '' p; do
  printf 'f %s %s %s\n' "$(sha256sum < "$p" | cut -d' ' -f1)" "$(stat -c '%s:%Y' "$p")" "$p"
done; } | LC_ALL=C sort > "$manifest"
wc -l < "$manifest"
