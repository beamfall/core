/* tslint:disable */
/* eslint-disable */

/**
 * Contrast-safe palette extracted from RGBA8 album artwork (`0xRRGGBB` colours).
 */
export class ExtractedPalette {
    private constructor();
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Swatch `index` colour as `0xRRGGBB`.
     */
    swatchColor(index: number): number;
    /**
     * Swatch `index` pixel weight fraction in `[0, 1]`.
     */
    swatchWeight(index: number): number;
    /**
     * Minimum WCAG 2.1 contrast ratio of `accent` across `[backdrop, backdropSecondary]`.
     */
    readonly accentContrast: number;
    /**
     * Vibrant accent colour as `0xRRGGBB` (`>= minContrast` over backdrop).
     */
    readonly accent: number;
    /**
     * Primary ambient backdrop colour as `0xRRGGBB`.
     */
    readonly backdrop: number;
    /**
     * Secondary ambient backdrop colour as `0xRRGGBB`.
     */
    readonly backdropSecondary: number;
    /**
     * Dominant artwork colour as `0xRRGGBB`.
     */
    readonly dominant: number;
    /**
     * Minimum WCAG 2.1 contrast ratio of `ink` across `[backdrop, backdropSecondary]`.
     */
    readonly inkContrast: number;
    /**
     * Primary foreground ink colour as `0xRRGGBB` (`>= minContrast` over backdrop).
     */
    readonly ink: number;
    /**
     * Minimum WCAG 2.1 contrast ratio of `inkSecondary` across `[backdrop, backdropSecondary]`.
     */
    readonly inkSecondaryContrast: number;
    /**
     * Secondary foreground ink colour as `0xRRGGBB` (`>= minContrast` over backdrop).
     */
    readonly inkSecondary: number;
    /**
     * Whether the generated ambient backdrop is dark.
     */
    readonly isDarkBackdrop: boolean;
    /**
     * Number of valid representative swatches.
     */
    readonly swatchCount: number;
}

/**
 * Evaluated lyric line focus/glow/dim state.
 */
export class LyricsLineFocus {
    private constructor();
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Normalized blur `[0, 1]`.
     */
    readonly blur: number;
    /**
     * Complementary dim factor.
     */
    readonly dim: number;
    /**
     * Active line focus in `[0, 1]`.
     */
    readonly focus: number;
    /**
     * Glow intensity.
     */
    readonly glow: number;
    /**
     * Linear line progress in `[0, 1]`.
     */
    readonly lineProgress: number;
    /**
     * Opacity multiplier in `[0.18, 1.0]`.
     */
    readonly opacity: number;
    /**
     * Scale multiplier.
     */
    readonly scale: number;
}

/**
 * Evaluated CD+G-aligned calm reactive backdrop parameters.
 */
export class LyricsStageBackdrop {
    private constructor();
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Base backdrop sRGB `[r, g, b]`.
     */
    readonly baseRgb: Float64Array;
    /**
     * Primary glow center `[x, y]`.
     */
    readonly primaryCenter: Float64Array;
    /**
     * Primary glow sRGB `[r, g, b]`.
     */
    readonly primaryGlowRgb: Float64Array;
    /**
     * Primary glow radius.
     */
    readonly primaryRadius: number;
    /**
     * Primary glow strength.
     */
    readonly primaryStrength: number;
    /**
     * Calm reactive pulse in `[0, 1]`.
     */
    readonly reactivePulse: number;
    /**
     * Secondary glow center `[x, y]`.
     */
    readonly secondaryCenter: Float64Array;
    /**
     * Secondary glow sRGB `[r, g, b]`.
     */
    readonly secondaryGlowRgb: Float64Array;
    /**
     * Secondary glow radius.
     */
    readonly secondaryRadius: number;
    /**
     * Secondary glow strength.
     */
    readonly secondaryStrength: number;
    /**
     * Vignette strength.
     */
    readonly vignetteStrength: number;
}

/**
 * Evaluated ELRC/LRC word-sweep state.
 */
export class LyricsWordSweep {
    private constructor();
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Calm glow in `[0, 1]`.
     */
    readonly glow: number;
    /**
     * Active highlight envelope in `[0, 1]`.
     */
    readonly highlight: number;
    /**
     * Whether the word is currently sweeping.
     */
    readonly isActive: boolean;
    /**
     * Whether the word is fully sung.
     */
    readonly isSung: boolean;
    /**
     * Word progress in `[0, 1]`.
     */
    readonly progress: number;
}

/**
 * Configuration for [`extractPalette`].
 */
export class PaletteExtractConfig {
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Creates the default palette-extraction configuration (`oscillux_palette_extract_config_default`).
     */
    constructor();
    /**
     * Ambient backdrop polarity (`0` dark, `1` light, `2` auto).
     */
    backdropMode: number;
    /**
     * Maximum representative swatches (`1..=8`).
     */
    maxSwatches: number;
    /**
     * Minimum WCAG 2.1 contrast ratio (`1.0..=21.0`, default `4.5`).
     */
    minContrast: number;
}

/**
 * Configuration for Photo Ambient & Ken Burns framing.
 */
export class PhotoSlideConfig {
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Creates defaults via `oscillux_photo_slide_config_default`.
     */
    constructor();
    amplitude: number;
    beats: number;
    direction: number;
    fit: number;
    frameAspect: number;
    motion: number;
    orientation: number;
    panBiasX: number;
    panBiasY: number;
    photoHeight: number;
    photoWidth: number;
    reduceMotion: number;
    salientX0: number;
    salientX1: number;
    salientY0: number;
    salientY1: number;
}

/**
 * Configuration for Photo Ambient transitions.
 */
export class PhotoTransitionConfig {
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Creates defaults via `oscillux_photo_transition_config_default`.
     */
    constructor();
    durationSeconds: number;
    maxBlurRadius: number;
    reduceMotion: number;
    style: number;
}

/**
 * Evaluated Photo Ambient transition curves.
 */
export class PhotoTransitionSample {
    private constructor();
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Eased progress in `[0, 1]`.
     */
    readonly easedProgress: number;
    /**
     * Effective duration in seconds.
     */
    readonly effectiveDurationSeconds: number;
    /**
     * Effective transition style after `reduceMotion`.
     */
    readonly effectiveStyle: number;
    /**
     * Incoming normalized blur radius.
     */
    readonly incomingBlur: number;
    /**
     * Incoming slide opacity.
     */
    readonly incomingOpacity: number;
    /**
     * Iris aperture progress.
     */
    readonly irisProgress: number;
    /**
     * Outgoing normalized blur radius.
     */
    readonly outgoingBlur: number;
    /**
     * Outgoing slide opacity.
     */
    readonly outgoingOpacity: number;
    /**
     * Light-sweep glow intensity.
     */
    readonly sweepGlow: number;
    /**
     * Light-sweep position.
     */
    readonly sweepPosition: number;
}

/**
 * Evaluated Ken Burns window in display photo UV `[0, 1]^2`.
 */
export class PhotoWindow {
    private constructor();
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Window center X.
     */
    readonly centerX: number;
    /**
     * Window center Y.
     */
    readonly centerY: number;
    /**
     * Salient focal point X in viewport `[0, 1]`.
     */
    readonly focusX: number;
    /**
     * Salient focal point Y in viewport `[0, 1]`.
     */
    readonly focusY: number;
    /**
     * Window half-height.
     */
    readonly halfH: number;
    /**
     * Window half-width.
     */
    readonly halfW: number;
    /**
     * Effective Ken Burns path progress in `[0, 1]`.
     */
    readonly pathProgress: number;
    /**
     * Effective zoom factor.
     */
    readonly zoom: number;
}

/**
 * Configuration for Oscillux Sweet Fades (`OscilluxSweetFadeConfig`).
 */
export class SweetFadeConfig {
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Creates defaults via `oscillux_sweet_fade_config_default`.
     */
    constructor();
    /**
     * When `true`, forces a seamless gapless bypass for consecutive album tracks.
     */
    consecutiveAlbumTracks: boolean;
    curve: number;
    /**
     * Whether to apply LUFS loudness matching.
     */
    matchLoudness: boolean;
    maxGainDb: number;
    maxOverlapMs: number;
    maxTruePeakDbtp: number;
    minGainDb: number;
    minOverlapMs: number;
    silenceThresholdDb: number;
    targetLufs: number;
    targetOverlapMs: number;
}

/**
 * Crossfade gain curve shape (`OSCILLUX_SWEET_FADE_CURVE_*`).
 */
export enum SweetFadeCurve {
    EqualPower = 0,
    Linear = 1,
    SCurve = 2,
}

/**
 * Instantaneous loudness-matched crossfade gain pair (`OscilluxSweetFadeGains`).
 */
export class SweetFadeGains {
    private constructor();
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Incoming track linear gain multiplier.
     */
    readonly inGain: number;
    /**
     * Outgoing track linear gain multiplier.
     */
    readonly outGain: number;
}

/**
 * Planned crossfade or gapless-album bypass schedule (`OscilluxSweetFadePlan`).
 */
export class SweetFadePlan {
    private constructor();
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Evaluates loudness-matched crossfade gains at normalized progress in `[0, 1]`
     * (`oscillux_sweet_fade_eval_gains`).
     */
    evalGains(progress: number): SweetFadeGains;
    /**
     * Curve identifier (`SweetFadeCurve`).
     */
    readonly curve: number;
    /**
     * Detected natural intro ramp duration of the incoming track in milliseconds.
     */
    readonly inFadeMs: number;
    /**
     * Loudness-matched linear gain multiplier for the incoming track.
     */
    readonly inGain: number;
    /**
     * Whether `consecutiveAlbumTracks` forced a gapless bypass.
     */
    readonly isGaplessBypass: boolean;
    /**
     * Detected natural fade-out ramp duration of the outgoing track in milliseconds.
     */
    readonly outFadeMs: number;
    /**
     * Loudness-matched linear gain multiplier for the outgoing track.
     */
    readonly outGain: number;
    /**
     * Media timestamp in the outgoing track (ms) where the incoming track begins.
     */
    readonly outStartMs: number;
    /**
     * Crossfade overlap duration in milliseconds (`0` for gapless bypass).
     */
    readonly overlapMs: number;
    /**
     * Leading silence trimmed from the incoming track in milliseconds.
     */
    readonly trimInMs: number;
    /**
     * Trailing silence trimmed from the outgoing track in milliseconds.
     */
    readonly trimOutMs: number;
}

/**
 * Per-track metadata for Sweet Fades planning (`OscilluxSweetFadeTrack`).
 */
export class SweetFadeTrack {
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Creates a track metadata record for `sweetFadePlan`.
     */
    constructor(durationMs: number, integratedLufs: number, truePeakLinear: number);
    durationMs: number;
    integratedLufs: number;
    truePeakLinear: number;
}

/**
 * Streaming audio waveform accumulator (`OscilluxWaveform`) with preallocated bucket output.
 */
export class Waveform {
    free(): void;
    [Symbol.dispose](): void;
    /**
     * Peak amplitude of bucket `index`.
     */
    bucketPeak(index: number): number;
    /**
     * RMS amplitude of bucket `index`.
     */
    bucketRms(index: number): number;
    /**
     * Byte offset in wasm memory of `[peak0, rms0, peak1, rms1, ...]` (`Float32Array`).
     */
    bucketsPtr(): number;
    /**
     * Finalizes the stream into the preallocated bucket buffer (`bucketsPtr`) and summary.
     */
    finish(): number;
    /**
     * Creates a streaming waveform accumulator targeting `bucketCount` buckets over `totalFrames`
     * PCM frames (`oscillux_waveform_create`).
     */
    constructor(totalFrames: number, channels: number, bucketCount: number);
    /**
     * Normalizes the finalized buckets in place so the peak becomes `1.0`, returning the scale.
     */
    normalize(): number;
    /**
     * Feeds interleaved int16 PCM samples; returns a status.
     */
    pushI16(samples: Int16Array | number[]): number;
    /**
     * Feeds interleaved float32 PCM samples; returns a status.
     */
    push(samples: Float32Array | number[]): number;
    /**
     * Resets the streaming waveform handle for a new stream without allocating.
     */
    reset(totalFrames: number, channels: number): number;
    /**
     * Number of active (`peak > 0`) buckets in the finalized summary.
     */
    readonly activeBuckets: number;
    /**
     * Number of buckets in the buffer.
     */
    readonly bucketCount: number;
    /**
     * Total frames processed in the finalized summary.
     */
    readonly frameCount: number;
    /**
     * Global peak amplitude from the finalized summary.
     */
    readonly peak: number;
    /**
     * Global RMS amplitude from the finalized summary.
     */
    readonly rms: number;
}

/**
 * Returns `OSCILLUX_ABI_VERSION` of the linked core.
 */
export function abiVersion(): number;

/**
 * Extracts a deterministic, WCAG contrast-safe palette from RGBA8 `rgba` bytes
 * (`oscillux_palette_extract`).
 */
export function extractPalette(rgba: Uint8Array | number[], config: PaletteExtractConfig): ExtractedPalette;

/**
 * Evaluates line focus, glow, and dim state (`oscillux_lyrics_line_focus`).
 */
export function lyricsLineFocus(now_ms: number, start_ms: number, end_ms: number, line_offset: number, reduce_motion: boolean): LyricsLineFocus;

/**
 * Evaluates calm reactive stage backdrop parameters (`oscillux_lyrics_stage_backdrop`).
 */
export function lyricsStageBackdrop(stage_r: number, stage_g: number, stage_b: number, now_ms: number, aspect: number, amplitude: number, bass: number, beat_phase: number, is_playing: boolean, reduce_motion: boolean): LyricsStageBackdrop;

/**
 * Evaluates word-sweep progress (`oscillux_lyrics_word_sweep`).
 */
export function lyricsWordSweep(now_ms: number, start_ms: number, end_ms: number, edge_softness: number, reduce_motion: boolean): LyricsWordSweep;

/**
 * WCAG 2.1 contrast ratio (`1.0..=21.0`) between two `0xRRGGBB` colours
 * (`oscillux_palette_contrast_ratio`).
 */
export function paletteContrastRatio(aRgb24: number, bRgb24: number): number;

/**
 * Computes display aspect ratio (`oscillux_photo_display_aspect`).
 */
export function photoDisplayAspect(orientation: number, raw_width: number, raw_height: number): number;

/**
 * Evaluates photo transition curves (`oscillux_photo_evaluate_transition`).
 */
export function photoEvaluateTransition(config: PhotoTransitionConfig, raw_progress: number): PhotoTransitionSample;

/**
 * Evaluates the Ken Burns window (`oscillux_photo_evaluate_window`).
 */
export function photoEvaluateWindow(config: PhotoSlideConfig, progress: number, beat_phase: number): PhotoWindow;

/**
 * Short English description of a status code (0 ok, -1 null, -2 invalid argument, -3 panic).
 */
export function statusString(status: number): string;

/**
 * Plans a smart crossfade or gapless-album bypass from track metadata and flat `[peak, rms, ...]`
 * waveform buckets (`oscillux_sweet_fade_plan`).
 */
export function sweetFadePlan(config: SweetFadeConfig, outgoing: SweetFadeTrack, outBucketsFlat: Float32Array | number[], incoming: SweetFadeTrack, inBucketsFlat: Float32Array | number[]): SweetFadePlan;

/**
 * Release version of the linked core, packed as `major << 16 | minor << 8 | patch`.
 */
export function version(): number;

/**
 * The wasm memory every `*Ptr()` offset refers to. Obtain views after constructing adapters
 * and recreate them after any memory growth.
 */
export function wasmMemory(): WebAssembly.Memory;

/**
 * One-shot float32 PCM waveform envelope: returns flat `[peak0, rms0, ...]`
 * (`oscillux_waveform_compute_f32`).
 */
export function waveformCompute(samples: Float32Array | number[], channels: number, bucketCount: number): Float32Array;

/**
 * One-shot int16 PCM waveform envelope: returns flat `[peak0, rms0, ...]`
 * (`oscillux_waveform_compute_i16`).
 */
export function waveformComputeI16(samples: Int16Array | number[], channels: number, bucketCount: number): Float32Array;

/**
 * Maps flat `[startSec0, endSec0, kind0, ...]` markers onto `bucketCount` buckets over
 * `durationSeconds`; returns flat `[startBucket, endBucket, kind, valid, startNorm, endNorm, ...]`
 * (`oscillux_waveform_map_markers`).
 */
export function waveformMapMarkers(markersFlat: Float64Array | number[], durationSeconds: number, bucketCount: number): Float64Array;

/**
 * Resamples flat `[peak0, rms0, ...]` buckets into `dstBucketCount` buckets
 * (`oscillux_waveform_resample`).
 */
export function waveformResample(srcFlat: Float32Array | number[], dstBucketCount: number): Float32Array;

export type InitInput = RequestInfo | URL | Response | BufferSource | WebAssembly.Module;

export interface InitOutput {
    readonly memory: WebAssembly.Memory;
    readonly oscillux_waveform_destroy: (a: number) => void;
    readonly __wbg_extractedpalette_free: (a: number, b: number) => void;
    readonly __wbg_lyricslinefocus_free: (a: number, b: number) => void;
    readonly __wbg_lyricsstagebackdrop_free: (a: number, b: number) => void;
    readonly __wbg_lyricswordsweep_free: (a: number, b: number) => void;
    readonly __wbg_paletteextractconfig_free: (a: number, b: number) => void;
    readonly __wbg_photoslideconfig_free: (a: number, b: number) => void;
    readonly __wbg_phototransitionconfig_free: (a: number, b: number) => void;
    readonly __wbg_phototransitionsample_free: (a: number, b: number) => void;
    readonly __wbg_photowindow_free: (a: number, b: number) => void;
    readonly __wbg_sweetfadeconfig_free: (a: number, b: number) => void;
    readonly __wbg_sweetfadegains_free: (a: number, b: number) => void;
    readonly __wbg_sweetfadeplan_free: (a: number, b: number) => void;
    readonly __wbg_sweetfadetrack_free: (a: number, b: number) => void;
    readonly __wbg_waveform_free: (a: number, b: number) => void;
    readonly abiVersion: () => number;
    readonly extractPalette: (a: number, b: number, c: number) => [number, number, number];
    readonly extractedpalette_accent: (a: number) => number;
    readonly extractedpalette_accent_contrast: (a: number) => number;
    readonly extractedpalette_backdrop: (a: number) => number;
    readonly extractedpalette_backdrop_secondary: (a: number) => number;
    readonly extractedpalette_dominant: (a: number) => number;
    readonly extractedpalette_ink: (a: number) => number;
    readonly extractedpalette_ink_contrast: (a: number) => number;
    readonly extractedpalette_ink_secondary: (a: number) => number;
    readonly extractedpalette_ink_secondary_contrast: (a: number) => number;
    readonly extractedpalette_is_dark_backdrop: (a: number) => number;
    readonly extractedpalette_swatchColor: (a: number, b: number) => [number, number, number];
    readonly oscillux_lyrics_line_focus: (a: number, b: number, c: number, d: number, e: number, f: number) => number;
    readonly extractedpalette_swatchWeight: (a: number, b: number) => [number, number, number];
    readonly oscillux_lyrics_stage_backdrop: (a: number, b: number, c: number, d: number, e: number, f: number, g: number, h: number, i: number, j: number, k: number) => number;
    readonly extractedpalette_swatch_count: (a: number) => number;
    readonly oscillux_lyrics_word_sweep: (a: number, b: number, c: number, d: number, e: number, f: number) => number;
    readonly lyricsLineFocus: (a: number, b: number, c: number, d: number, e: number) => [number, number, number];
    readonly lyricsStageBackdrop: (a: number, b: number, c: number, d: number, e: number, f: number, g: number, h: number, i: number, j: number) => [number, number, number];
    readonly lyricsWordSweep: (a: number, b: number, c: number, d: number, e: number) => [number, number, number];
    readonly lyricslinefocus_blur: (a: number) => number;
    readonly lyricslinefocus_dim: (a: number) => number;
    readonly lyricslinefocus_focus: (a: number) => number;
    readonly lyricslinefocus_glow: (a: number) => number;
    readonly lyricslinefocus_line_progress: (a: number) => number;
    readonly lyricslinefocus_opacity: (a: number) => number;
    readonly lyricslinefocus_scale: (a: number) => number;
    readonly lyricsstagebackdrop_base_rgb: (a: number) => [number, number];
    readonly lyricsstagebackdrop_primary_center: (a: number) => [number, number];
    readonly lyricsstagebackdrop_primary_glow_rgb: (a: number) => [number, number];
    readonly lyricsstagebackdrop_primary_radius: (a: number) => number;
    readonly lyricsstagebackdrop_primary_strength: (a: number) => number;
    readonly lyricsstagebackdrop_reactive_pulse: (a: number) => number;
    readonly lyricsstagebackdrop_secondary_center: (a: number) => [number, number];
    readonly lyricsstagebackdrop_secondary_glow_rgb: (a: number) => [number, number];
    readonly lyricsstagebackdrop_secondary_radius: (a: number) => number;
    readonly lyricsstagebackdrop_secondary_strength: (a: number) => number;
    readonly oscillux_palette_contrast_ratio: (a: number, b: number, c: number) => number;
    readonly lyricsstagebackdrop_vignette_strength: (a: number) => number;
    readonly lyricswordsweep_glow: (a: number) => number;
    readonly lyricswordsweep_highlight: (a: number) => number;
    readonly lyricswordsweep_is_active: (a: number) => number;
    readonly lyricswordsweep_is_sung: (a: number) => number;
    readonly lyricswordsweep_progress: (a: number) => number;
    readonly paletteContrastRatio: (a: number, b: number) => number;
    readonly paletteextractconfig_backdrop_mode: (a: number) => number;
    readonly paletteextractconfig_max_swatches: (a: number) => number;
    readonly oscillux_photo_evaluate_window: (a: number, b: number, c: number, d: number) => number;
    readonly paletteextractconfig_min_contrast: (a: number) => number;
    readonly paletteextractconfig_new: () => number;
    readonly paletteextractconfig_set_backdrop_mode: (a: number, b: number) => void;
    readonly paletteextractconfig_set_max_swatches: (a: number, b: number) => void;
    readonly paletteextractconfig_set_min_contrast: (a: number, b: number) => void;
    readonly photoDisplayAspect: (a: number, b: number, c: number) => [number, number, number];
    readonly photoEvaluateTransition: (a: number, b: number) => [number, number, number];
    readonly photoEvaluateWindow: (a: number, b: number, c: number) => [number, number, number];
    readonly photoslideconfig_amplitude: (a: number) => number;
    readonly photoslideconfig_beats: (a: number) => number;
    readonly photoslideconfig_direction: (a: number) => number;
    readonly photoslideconfig_fit: (a: number) => number;
    readonly photoslideconfig_frame_aspect: (a: number) => number;
    readonly photoslideconfig_motion: (a: number) => number;
    readonly photoslideconfig_new: () => [number, number, number];
    readonly photoslideconfig_orientation: (a: number) => number;
    readonly photoslideconfig_pan_bias_x: (a: number) => number;
    readonly photoslideconfig_pan_bias_y: (a: number) => number;
    readonly photoslideconfig_photo_height: (a: number) => number;
    readonly photoslideconfig_photo_width: (a: number) => number;
    readonly photoslideconfig_reduce_motion: (a: number) => number;
    readonly photoslideconfig_salient_x0: (a: number) => number;
    readonly photoslideconfig_salient_x1: (a: number) => number;
    readonly photoslideconfig_salient_y0: (a: number) => number;
    readonly photoslideconfig_salient_y1: (a: number) => number;
    readonly photoslideconfig_set_amplitude: (a: number, b: number) => void;
    readonly photoslideconfig_set_beats: (a: number, b: number) => void;
    readonly photoslideconfig_set_direction: (a: number, b: number) => void;
    readonly photoslideconfig_set_fit: (a: number, b: number) => void;
    readonly oscillux_sweet_fade_plan: (a: number, b: number, c: number, d: number, e: number, f: number, g: number, h: number) => number;
    readonly photoslideconfig_set_frame_aspect: (a: number, b: number) => void;
    readonly photoslideconfig_set_motion: (a: number, b: number) => void;
    readonly photoslideconfig_set_orientation: (a: number, b: number) => void;
    readonly photoslideconfig_set_pan_bias_x: (a: number, b: number) => void;
    readonly photoslideconfig_set_pan_bias_y: (a: number, b: number) => void;
    readonly photoslideconfig_set_photo_height: (a: number, b: number) => void;
    readonly oscillux_sweet_fade_eval_gains: (a: number, b: number, c: number) => number;
    readonly photoslideconfig_set_photo_width: (a: number, b: number) => void;
    readonly photoslideconfig_set_reduce_motion: (a: number, b: number) => void;
    readonly photoslideconfig_set_salient_x0: (a: number, b: number) => void;
    readonly photoslideconfig_set_salient_x1: (a: number, b: number) => void;
    readonly photoslideconfig_set_salient_y0: (a: number, b: number) => void;
    readonly photoslideconfig_set_salient_y1: (a: number, b: number) => void;
    readonly phototransitionconfig_duration_seconds: (a: number) => number;
    readonly oscillux_waveform_compute_f32: (a: number, b: number, c: number, d: number, e: number, f: number) => number;
    readonly phototransitionconfig_max_blur_radius: (a: number) => number;
    readonly phototransitionconfig_new: () => [number, number, number];
    readonly oscillux_waveform_resample: (a: number, b: number, c: number, d: number, e: number) => number;
    readonly phototransitionconfig_reduce_motion: (a: number) => number;
    readonly phototransitionconfig_set_duration_seconds: (a: number, b: number) => void;
    readonly phototransitionconfig_set_max_blur_radius: (a: number, b: number) => void;
    readonly phototransitionconfig_set_reduce_motion: (a: number, b: number) => void;
    readonly phototransitionconfig_set_style: (a: number, b: number) => void;
    readonly phototransitionconfig_style: (a: number) => number;
    readonly oscillux_waveform_create: (a: bigint, b: number, c: number, d: number) => number;
    readonly phototransitionsample_eased_progress: (a: number) => number;
    readonly phototransitionsample_effective_duration_seconds: (a: number) => number;
    readonly phototransitionsample_effective_style: (a: number) => number;
    readonly phototransitionsample_incoming_blur: (a: number) => number;
    readonly phototransitionsample_incoming_opacity: (a: number) => number;
    readonly phototransitionsample_iris_progress: (a: number) => number;
    readonly oscillux_palette_extract: (a: number, b: number, c: number, d: number) => number;
    readonly oscillux_palette_extract_config_default: (a: number) => number;
    readonly oscillux_photo_display_aspect: (a: number, b: number, c: number, d: number) => number;
    readonly oscillux_photo_evaluate_transition: (a: number, b: number, c: number) => number;
    readonly oscillux_photo_slide_config_default: (a: number) => number;
    readonly oscillux_photo_transition_config_default: (a: number) => number;
    readonly oscillux_status_string: (a: number) => number;
    readonly oscillux_sweet_fade_config_default: (a: number) => number;
    readonly oscillux_version: () => number;
    readonly oscillux_waveform_compute_i16: (a: number, b: number, c: number, d: number, e: number, f: number) => number;
    readonly oscillux_waveform_finish: (a: number, b: number, c: number, d: number) => number;
    readonly oscillux_waveform_map_markers: (a: number, b: number, c: number, d: number, e: number) => number;
    readonly oscillux_waveform_normalize: (a: number, b: number, c: number) => number;
    readonly oscillux_waveform_push_f32: (a: number, b: number, c: number) => number;
    readonly oscillux_waveform_push_i16: (a: number, b: number, c: number) => number;
    readonly oscillux_waveform_reset: (a: number, b: bigint, c: number) => number;
    readonly phototransitionsample_outgoing_blur: (a: number) => number;
    readonly phototransitionsample_outgoing_opacity: (a: number) => number;
    readonly phototransitionsample_sweep_glow: (a: number) => number;
    readonly phototransitionsample_sweep_position: (a: number) => number;
    readonly photowindow_center_x: (a: number) => number;
    readonly photowindow_center_y: (a: number) => number;
    readonly photowindow_focus_x: (a: number) => number;
    readonly photowindow_focus_y: (a: number) => number;
    readonly photowindow_half_h: (a: number) => number;
    readonly photowindow_half_w: (a: number) => number;
    readonly photowindow_path_progress: (a: number) => number;
    readonly photowindow_zoom: (a: number) => number;
    readonly statusString: (a: number) => [number, number];
    readonly sweetFadePlan: (a: number, b: number, c: number, d: number, e: number, f: number, g: number) => [number, number, number];
    readonly sweetfadeconfig_consecutive_album_tracks: (a: number) => number;
    readonly sweetfadeconfig_curve: (a: number) => number;
    readonly oscillux_abi_version: () => number;
    readonly sweetfadeconfig_match_loudness: (a: number) => number;
    readonly sweetfadeconfig_max_gain_db: (a: number) => number;
    readonly sweetfadeconfig_max_overlap_ms: (a: number) => number;
    readonly sweetfadeconfig_max_true_peak_dbtp: (a: number) => number;
    readonly sweetfadeconfig_min_gain_db: (a: number) => number;
    readonly sweetfadeconfig_min_overlap_ms: (a: number) => number;
    readonly sweetfadeconfig_new: () => [number, number, number];
    readonly sweetfadeconfig_set_consecutive_album_tracks: (a: number, b: number) => void;
    readonly sweetfadeconfig_set_curve: (a: number, b: number) => void;
    readonly sweetfadeconfig_set_match_loudness: (a: number, b: number) => void;
    readonly sweetfadeconfig_set_max_gain_db: (a: number, b: number) => void;
    readonly sweetfadeconfig_set_max_overlap_ms: (a: number, b: number) => void;
    readonly sweetfadeconfig_set_max_true_peak_dbtp: (a: number, b: number) => void;
    readonly sweetfadeconfig_set_min_gain_db: (a: number, b: number) => void;
    readonly sweetfadeconfig_set_min_overlap_ms: (a: number, b: number) => void;
    readonly sweetfadeconfig_set_silence_threshold_db: (a: number, b: number) => void;
    readonly sweetfadeconfig_set_target_lufs: (a: number, b: number) => void;
    readonly sweetfadeconfig_set_target_overlap_ms: (a: number, b: number) => void;
    readonly sweetfadeconfig_silence_threshold_db: (a: number) => number;
    readonly sweetfadeconfig_target_lufs: (a: number) => number;
    readonly sweetfadeconfig_target_overlap_ms: (a: number) => number;
    readonly sweetfadegains_in_gain: (a: number) => number;
    readonly sweetfadegains_out_gain: (a: number) => number;
    readonly sweetfadeplan_curve: (a: number) => number;
    readonly sweetfadeplan_evalGains: (a: number, b: number) => [number, number, number];
    readonly sweetfadeplan_in_fade_ms: (a: number) => number;
    readonly sweetfadeplan_in_gain: (a: number) => number;
    readonly sweetfadeplan_is_gapless_bypass: (a: number) => number;
    readonly sweetfadeplan_out_fade_ms: (a: number) => number;
    readonly sweetfadeplan_out_gain: (a: number) => number;
    readonly sweetfadeplan_out_start_ms: (a: number) => number;
    readonly sweetfadeplan_overlap_ms: (a: number) => number;
    readonly sweetfadeplan_trim_in_ms: (a: number) => number;
    readonly sweetfadeplan_trim_out_ms: (a: number) => number;
    readonly sweetfadetrack_duration_ms: (a: number) => number;
    readonly sweetfadetrack_integrated_lufs: (a: number) => number;
    readonly sweetfadetrack_new: (a: number, b: number, c: number) => number;
    readonly sweetfadetrack_set_duration_ms: (a: number, b: number) => void;
    readonly sweetfadetrack_set_integrated_lufs: (a: number, b: number) => void;
    readonly sweetfadetrack_set_true_peak_linear: (a: number, b: number) => void;
    readonly sweetfadetrack_true_peak_linear: (a: number) => number;
    readonly version: () => number;
    readonly wasmMemory: () => any;
    readonly waveformCompute: (a: number, b: number, c: number, d: number) => [number, number, number, number];
    readonly waveformComputeI16: (a: number, b: number, c: number, d: number) => [number, number, number, number];
    readonly waveformMapMarkers: (a: number, b: number, c: number, d: number) => [number, number, number, number];
    readonly waveformResample: (a: number, b: number, c: number) => [number, number, number, number];
    readonly waveform_active_buckets: (a: number) => number;
    readonly waveform_bucketPeak: (a: number, b: number) => [number, number, number];
    readonly waveform_bucketRms: (a: number, b: number) => [number, number, number];
    readonly waveform_bucket_count: (a: number) => number;
    readonly waveform_bucketsPtr: (a: number) => number;
    readonly waveform_finish: (a: number) => number;
    readonly waveform_frame_count: (a: number) => number;
    readonly waveform_new: (a: number, b: number, c: number) => [number, number, number];
    readonly waveform_normalize: (a: number) => number;
    readonly waveform_peak: (a: number) => number;
    readonly waveform_push: (a: number, b: number, c: number) => number;
    readonly waveform_pushI16: (a: number, b: number, c: number) => number;
    readonly waveform_reset: (a: number, b: number, c: number) => number;
    readonly waveform_rms: (a: number) => number;
    readonly __wbindgen_externrefs: WebAssembly.Table;
    readonly __wbindgen_malloc: (a: number, b: number) => number;
    readonly __wbindgen_free: (a: number, b: number, c: number) => void;
    readonly __externref_table_dealloc: (a: number) => void;
    readonly __wbindgen_start: () => void;
}

export type SyncInitInput = BufferSource | WebAssembly.Module;

/**
 * Instantiates the given `module`, which can either be bytes or
 * a precompiled `WebAssembly.Module`.
 *
 * @param {{ module: SyncInitInput }} module - Passing `SyncInitInput` directly is deprecated.
 *
 * @returns {InitOutput}
 */
export function initSync(module: { module: SyncInitInput } | SyncInitInput): InitOutput;

/**
 * If `module_or_path` is {RequestInfo} or {URL}, makes a request and
 * for everything else, calls `WebAssembly.instantiate` directly.
 *
 * @param {{ module_or_path: InitInput | Promise<InitInput> }} module_or_path - Passing `InitInput` directly is deprecated.
 *
 * @returns {Promise<InitOutput>}
 */
export default function __wbg_init (module_or_path?: { module_or_path: InitInput | Promise<InitInput> } | InitInput | Promise<InitInput>): Promise<InitOutput>;
