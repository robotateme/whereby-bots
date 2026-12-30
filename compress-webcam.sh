#!/bin/sh
set -eu

if [ "$#" -gt 2 ] || [ -z "${1-video-examples}" ]; then
    printf 'Использование: %s [каталог с MP4] [standard|light]\n' "$0" >&2
    exit 2
fi

directory=${1-video-examples}
case "$directory" in
    /*) ;;
    *) directory=./$directory ;;
esac
if [ ! -d "$directory" ]; then
    printf 'Каталог не найден: %s\n' "$directory" >&2
    exit 2
fi

for tool in ffmpeg ffprobe sha256sum; do
    if ! command -v "$tool" >/dev/null 2>&1; then
        printf 'Требуется %s в PATH\n' "$tool" >&2
        exit 2
    fi
done

case "${2-standard}" in
    standard)
        output_directory=$directory/webcam
        width=480 height=360 fps=15 max_rate=500k buffer=1000k
        ;;
    light)
        output_directory=$directory/webcam/light
        width=320 height=240 fps=12 max_rate=260k buffer=520k
        ;;
    *) printf 'Неизвестный профиль: %s\n' "$2" >&2; exit 2 ;;
esac
mkdir -p -- "$output_directory"
profile=${width}x${height}-${fps}fps-v1
video_filter="fps=$fps,scale=w='min(iw,$width)':h='min(ih,$height)':force_original_aspect_ratio=decrease:force_divisible_by=2:flags=lanczos"
trap 'exit 130' INT
trap 'exit 143' TERM

compress_video() (
    input=$1
    output=$output_directory/${input##*/}
    source_stamp=$(stat -c '%d:%i:%s:%y:%z' -- "$input") || exit 1
    source_digest=$(sha256sum < "$input") || exit 1
    source_digest=${source_digest%% *}
    if [ -f "$output" ]; then
        metadata=$(ffprobe -v error -show_entries format_tags=whereby_webcam_profile,whereby_webcam_source \
            -of default=noprint_wrappers=1 "$output" 2>/dev/null) || metadata=
        if printf '%s\n' "$metadata" | grep -Fxq "TAG:whereby_webcam_profile=$profile" &&
            printf '%s\n' "$metadata" | grep -Fxq "TAG:whereby_webcam_source=$source_digest"; then
            printf '%s — сжатая копия актуальна\n' "$output"
            exit 0
        fi
    fi

    current_profile=$(ffprobe -v error -show_entries format_tags=whereby_webcam_profile \
        -of default=noprint_wrappers=1:nokey=1 "$input") || exit 1
    work=$(mktemp -d -- "$output_directory/.webcam.XXXXXX") || exit 1
    trap 'rm -f -- "$work/video.mp4" "$work/output.mp4"; rmdir -- "$work"' EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM

    if [ "$current_profile" = "$profile" ]; then
        set -- -i "$input" -map 0:V:0 -map 0:a:0 -c copy
    else
        ffmpeg -hide_banner -loglevel error -nostdin -i "$input" \
            -map 0:V:0 -an -map_metadata -1 -vf "$video_filter" \
            -c:v libx264 -preset slow -crf 26 -maxrate "$max_rate" -bufsize "$buffer" -pix_fmt yuv420p \
            "$work/video.mp4" || exit 1

        duration=$(ffprobe -v error -select_streams v:0 -show_entries stream=duration \
            -of default=noprint_wrappers=1:nokey=1 "$work/video.mp4") || exit 1
        case "$duration" in
            ''|*[!0-9.]*) printf 'Не определена длительность видео: %s\n' "$input" >&2; exit 1 ;;
        esac

        audio_index=$(ffprobe -v error -select_streams a:0 -show_entries stream=index \
            -of default=noprint_wrappers=1:nokey=1 "$input") || exit 1
        if [ -n "$audio_index" ]; then
            set -- -i "$input"
        else
            set -- -f lavfi -i 'anullsrc=channel_layout=mono:sample_rate=48000'
        fi
        set -- -i "$work/video.mp4" "$@" -map 0:v:0 -map 1:a:0 -c:v copy \
            -af "apad=whole_dur=$duration,atrim=duration=$duration" \
            -c:a aac -ac 1 -ar 48000 -b:a 64k
    fi

    ffmpeg -hide_banner -loglevel error -nostdin "$@" -map_metadata -1 \
        -movflags +faststart+use_metadata_tags -metadata "whereby_webcam_profile=$profile" \
        -metadata "whereby_webcam_source=$source_digest" \
        "$work/output.mp4" || exit 1

    streams=$(ffprobe -v error -show_entries stream=codec_name -of csv=p=0 "$work/output.mp4") || exit 1
    if [ "$streams" != "$(printf 'h264\naac')" ]; then
        printf 'Не удалось проверить видео и звук: %s\n' "$input" >&2
        exit 1
    fi
    if [ "$(stat -c '%d:%i:%s:%y:%z' -- "$input")" != "$source_stamp" ]; then
        printf 'Файл изменился во время обработки: %s\n' "$input" >&2
        exit 1
    fi
    original_size=$(stat -c '%s' -- "$input") || exit 1
    output_size=$(stat -c '%s' -- "$work/output.mp4") || exit 1
    chmod --reference="$input" -- "$work/output.mp4" || exit 1
    mv -fT -- "$work/output.mp4" "$output" || exit 1
    printf '%s → %s (%s → %s байт)\n' "$input" "$output" "$original_size" "$output_size"
)

found=0
failed=0
for input in "$directory"/*.[mM][pP]4 "$directory"/.*.[mM][pP]4; do
    if [ ! -f "$input" ] || [ -L "$input" ]; then
        continue
    fi
    found=1
    if ! compress_video "$input"; then
        printf 'Не удалось подготовить копию: %s\n' "$input" >&2
        failed=1
    fi
done

if [ "$found" -eq 0 ]; then
    printf 'В каталоге нет файлов MP4: %s\n' "$directory"
fi
exit "$failed"
