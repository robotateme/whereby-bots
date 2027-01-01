#!/bin/sh
set -eu

if [ "$#" -ne 2 ]; then
    printf 'Использование: %s VERSION COMMIT\n' "$0" >&2
    exit 2
fi
version=$1
commit=$2
case "$version" in
    ''|*[!A-Za-z0-9._+-]*) printf 'Недопустимая версия: %s\n' "$version" >&2; exit 2 ;;
esac

project_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ui_bundle=$project_dir/ui/build/linux/x64/release/bundle
if [ ! -x "$project_dir/bot" ] || [ ! -x "$project_dir/browser/chrome-linux64/chrome" ] || [ ! -x "$ui_bundle/whereby_bots_ui" ]; then
    printf 'Сначала выполните make build, make setup-browser и make ui-check.\n' >&2
    exit 2
fi

dist_dir=$project_dir/dist
mkdir -p -- "$dist_dir"
stage_dir=$(mktemp -d)
trap 'rm -rf -- "$stage_dir"' EXIT HUP INT TERM
bundle_name="whereby-bots-linux-amd64-$version"
bundle_dir=$stage_dir/$bundle_name
mkdir -p -- "$bundle_dir/ui"
cp -- "$project_dir/bot" "$bundle_dir/bot"
cp -R -- "$project_dir/browser" "$bundle_dir/browser"
cp -R -- "$ui_bundle/." "$bundle_dir/ui/"
cp -- "$project_dir/README.md" "$project_dir/INSTALL.md" \
    "$project_dir/config.example.yaml" "$project_dir/config.watcher.example.yaml" "$bundle_dir/"
printf 'version=%s\ncommit=%s\n' "$version" "$commit" > "$bundle_dir/BUILD-INFO"
chmod 0755 "$bundle_dir/bot" "$bundle_dir/ui/whereby_bots_ui"
archive=$dist_dir/$bundle_name.tar.gz
tar -C "$stage_dir" -czf "$archive" "$bundle_name"
printf 'Создан %s\n' "$archive"
