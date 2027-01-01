#!/usr/bin/env sh
set -eu

project_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
backup_dir=$(mktemp -d)
restore_sources() {
  if [ -f "$backup_dir/pubspec.yaml" ]; then
    cp "$backup_dir/pubspec.yaml" "$project_dir/pubspec.yaml"
  fi
  if [ -f "$backup_dir/main.dart" ]; then
    cp "$backup_dir/main.dart" "$project_dir/lib/main.dart"
  fi
  rm -rf "$backup_dir"
}
trap restore_sources EXIT

cp "$project_dir/pubspec.yaml" "$backup_dir/pubspec.yaml"
cp "$project_dir/lib/main.dart" "$backup_dir/main.dart"
flutter create --platforms=linux --project-name=whereby_bots_ui "$project_dir"
rm -rf "$project_dir/test" "$project_dir/README.md"
