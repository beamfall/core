"""Score aligned, trusted local SDR clips from the same source.

Example: python3 tools/transcode/compare.py reference.mp4 Beamfall=bf.mp4 Plex=plex.mp4 Jellyfin=jf.mp4
Use identical edit points and constant frame cadence. Supply complete muxed files, not URLs.
Display scores use the reference raster. Actual stream sizes are reported alongside
quality so different bitrates cannot be mistaken for identical workloads.
"""
import argparse
from fractions import Fraction
import json
from pathlib import Path
import subprocess
import tempfile


def probe(path):
    if not path.is_file():
        raise ValueError(f"missing local file {path}")
    data = json.loads(subprocess.check_output([
        "ffprobe", "-v", "error", "-protocol_whitelist", "file", "-count_frames",
        "-show_streams", "-of", "json", str(path.resolve())
    ]))
    videos = [s for s in data["streams"] if s["codec_type"] == "video"
              and not s["disposition"]["attached_pic"]]
    if len(videos) != 1:
        raise ValueError(f"{path} needs one video stream")
    video = videos[0]
    if video.get("color_transfer") in ("smpte2084", "arib-std-b67"):
        raise ValueError(f"{path} needs an SDR reference and SDR output")
    if video.get("sample_aspect_ratio", "1:1") != "1:1":
        raise ValueError(f"{path} must have square pixels")
    # Millisecond timestamps in Matroska can fall just before the same
    # frame in MP4. Check cadence before pairing by decoded frame index.
    rate = Fraction(video["avg_frame_rate"])
    times = json.loads(subprocess.check_output([
        "ffprobe", "-v", "error", "-protocol_whitelist", "file",
        "-select_streams", "V:0", "-show_entries", "frame=best_effort_timestamp_time",
        "-of", "json", str(path.resolve())
    ]))["frames"]
    if not times or len(times) != int(video["nb_read_frames"]) or rate <= 0:
        raise ValueError(f"{path} needs a complete constant-rate video")
    start = float(times[0]["best_effort_timestamp_time"])
    for i, frame in enumerate(times):
        elapsed = float(frame["best_effort_timestamp_time"]) - start
        if abs(elapsed * float(rate) - i) > 0.1:
            raise ValueError(f"{path} has a variable or discontinuous frame cadence")
    audio = [s for s in data["streams"] if s["codec_type"] == "audio"]
    return video, audio


def compare(reference, ref, candidate):
    video, audio = probe(candidate)
    fps = Fraction(ref["avg_frame_rate"])
    frames = int(ref["nb_read_frames"])
    if int(video["nb_read_frames"]) != frames or Fraction(video["avg_frame_rate"]) != fps:
        raise ValueError(f"{candidate} differs in frame count or cadence")
    with tempfile.TemporaryDirectory() as tmp:
        # A tagged stream and an untagged stream can trigger an implicit
        # matrix conversion in the filter graph. Require compatible tags.
        tags = []
        inferred = {}
        for key, option in (("color_space", "colorspace"), ("color_primaries", "color_primaries"),
                            ("color_transfer", "color_trc"), ("color_range", "range")):
            values = {s[key] for s in (ref, video) if s.get(key) not in (None, "unknown")}
            if len(values) > 1:
                raise ValueError(f"{candidate} differs in {key}")
            if values:
                value = values.pop()
                tags.append(f"{option}={value}")
                for label, stream in (("reference", ref), ("candidate", video)):
                    if stream.get(key) != value:
                        inferred[f"{label}.{key}"] = value
        metadata = "setparams=" + ":".join(tags) + "," if tags else ""
        graph = (f"[0:V:0]{metadata}scale={ref['width']}:{ref['height']}:flags=lanczos,"
                 "format=yuv420p,settb=1/1,setpts=N[d];"
                 f"[1:V:0]{metadata}format=yuv420p,settb=1/1,setpts=N[r];"
                 "[d][r]libvmaf=log_fmt=json:log_path=score.json:shortest=1")
        subprocess.run([
            "ffmpeg", "-nostdin", "-v", "error", "-xerror",
            "-protocol_whitelist", "file", "-i", str(candidate.resolve()),
            "-protocol_whitelist", "file", "-i", str(reference.resolve()),
            "-filter_complex", graph, "-an", "-f", "null", "-"
        ], check=True, cwd=tmp)
        scores = json.loads((Path(tmp) / "score.json").read_text())
    if len(scores["frames"]) != frames:
        raise ValueError(f"{candidate} incomplete quality comparison")
    result = dict(codec=video["codec_name"], width=video["width"], height=video["height"],
                  fps=str(fps), frames=frames, total_bps=round(candidate.stat().st_size*8*fps/frames),
                  vmaf=scores["pooled_metrics"]["vmaf"],
                  audio=[dict(codec=s["codec_name"], channels=s["channels"]) for s in audio])
    if inferred:
        result["assumed_color_tags"] = inferred
    if audio and "start_time" in audio[0] and "start_time" in video:
        result["audio_minus_video_start_ms"] = round(
            1000*(float(audio[0]["start_time"])-float(video["start_time"])), 3)
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("reference", type=Path)
    parser.add_argument("outputs", nargs="+", metavar="LABEL=FILE")
    args = parser.parse_args()
    results = {}
    try:
        ref, _ = probe(args.reference)
        for output in args.outputs:
            label, sep, name = output.partition("=")
            if not label or not sep or label in results:
                parser.error("each candidate needs a unique LABEL=FILE")
            results[label] = compare(args.reference, ref, Path(name))
    except (OSError, subprocess.CalledProcessError, KeyError, ValueError, ZeroDivisionError) as err:
        parser.error(str(err))
    print(json.dumps(results, indent=2, allow_nan=False))


if __name__ == "__main__":
    main()
