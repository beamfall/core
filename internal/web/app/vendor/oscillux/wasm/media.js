/* @ts-self-types="./media.d.ts" */

/**
 * Contrast-safe palette extracted from RGBA8 album artwork (`0xRRGGBB` colours).
 */
export class ExtractedPalette {
    static __wrap(ptr) {
        const obj = Object.create(ExtractedPalette.prototype);
        obj.__wbg_ptr = ptr;
        ExtractedPaletteFinalization.register(obj, obj.__wbg_ptr, obj);
        return obj;
    }
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        ExtractedPaletteFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_extractedpalette_free(ptr, 0);
    }
    /**
     * Vibrant accent colour as `0xRRGGBB` (`>= minContrast` over backdrop).
     * @returns {number}
     */
    get accent() {
        const ret = wasm.extractedpalette_accent(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Minimum WCAG 2.1 contrast ratio of `accent` across `[backdrop, backdropSecondary]`.
     * @returns {number}
     */
    get accentContrast() {
        const ret = wasm.extractedpalette_accent_contrast(this.__wbg_ptr);
        return ret;
    }
    /**
     * Primary ambient backdrop colour as `0xRRGGBB`.
     * @returns {number}
     */
    get backdrop() {
        const ret = wasm.extractedpalette_backdrop(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Secondary ambient backdrop colour as `0xRRGGBB`.
     * @returns {number}
     */
    get backdropSecondary() {
        const ret = wasm.extractedpalette_backdrop_secondary(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Dominant artwork colour as `0xRRGGBB`.
     * @returns {number}
     */
    get dominant() {
        const ret = wasm.extractedpalette_dominant(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Primary foreground ink colour as `0xRRGGBB` (`>= minContrast` over backdrop).
     * @returns {number}
     */
    get ink() {
        const ret = wasm.extractedpalette_ink(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Minimum WCAG 2.1 contrast ratio of `ink` across `[backdrop, backdropSecondary]`.
     * @returns {number}
     */
    get inkContrast() {
        const ret = wasm.extractedpalette_ink_contrast(this.__wbg_ptr);
        return ret;
    }
    /**
     * Secondary foreground ink colour as `0xRRGGBB` (`>= minContrast` over backdrop).
     * @returns {number}
     */
    get inkSecondary() {
        const ret = wasm.extractedpalette_ink_secondary(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Minimum WCAG 2.1 contrast ratio of `inkSecondary` across `[backdrop, backdropSecondary]`.
     * @returns {number}
     */
    get inkSecondaryContrast() {
        const ret = wasm.extractedpalette_ink_secondary_contrast(this.__wbg_ptr);
        return ret;
    }
    /**
     * Whether the generated ambient backdrop is dark.
     * @returns {boolean}
     */
    get isDarkBackdrop() {
        const ret = wasm.extractedpalette_is_dark_backdrop(this.__wbg_ptr);
        return ret !== 0;
    }
    /**
     * Swatch `index` colour as `0xRRGGBB`.
     * @param {number} index
     * @returns {number}
     */
    swatchColor(index) {
        const ret = wasm.extractedpalette_swatchColor(this.__wbg_ptr, index);
        if (ret[2]) {
            throw takeFromExternrefTable0(ret[1]);
        }
        return ret[0] >>> 0;
    }
    /**
     * Swatch `index` pixel weight fraction in `[0, 1]`.
     * @param {number} index
     * @returns {number}
     */
    swatchWeight(index) {
        const ret = wasm.extractedpalette_swatchWeight(this.__wbg_ptr, index);
        if (ret[2]) {
            throw takeFromExternrefTable0(ret[1]);
        }
        return ret[0];
    }
    /**
     * Number of valid representative swatches.
     * @returns {number}
     */
    get swatchCount() {
        const ret = wasm.extractedpalette_swatch_count(this.__wbg_ptr);
        return ret >>> 0;
    }
}
if (Symbol.dispose) ExtractedPalette.prototype[Symbol.dispose] = ExtractedPalette.prototype.free;

/**
 * Evaluated lyric line focus/glow/dim state.
 */
export class LyricsLineFocus {
    static __wrap(ptr) {
        const obj = Object.create(LyricsLineFocus.prototype);
        obj.__wbg_ptr = ptr;
        LyricsLineFocusFinalization.register(obj, obj.__wbg_ptr, obj);
        return obj;
    }
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        LyricsLineFocusFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_lyricslinefocus_free(ptr, 0);
    }
    /**
     * Normalized blur `[0, 1]`.
     * @returns {number}
     */
    get blur() {
        const ret = wasm.lyricslinefocus_blur(this.__wbg_ptr);
        return ret;
    }
    /**
     * Complementary dim factor.
     * @returns {number}
     */
    get dim() {
        const ret = wasm.lyricslinefocus_dim(this.__wbg_ptr);
        return ret;
    }
    /**
     * Active line focus in `[0, 1]`.
     * @returns {number}
     */
    get focus() {
        const ret = wasm.lyricslinefocus_focus(this.__wbg_ptr);
        return ret;
    }
    /**
     * Glow intensity.
     * @returns {number}
     */
    get glow() {
        const ret = wasm.lyricslinefocus_glow(this.__wbg_ptr);
        return ret;
    }
    /**
     * Linear line progress in `[0, 1]`.
     * @returns {number}
     */
    get lineProgress() {
        const ret = wasm.lyricslinefocus_line_progress(this.__wbg_ptr);
        return ret;
    }
    /**
     * Opacity multiplier in `[0.18, 1.0]`.
     * @returns {number}
     */
    get opacity() {
        const ret = wasm.lyricslinefocus_opacity(this.__wbg_ptr);
        return ret;
    }
    /**
     * Scale multiplier.
     * @returns {number}
     */
    get scale() {
        const ret = wasm.lyricslinefocus_scale(this.__wbg_ptr);
        return ret;
    }
}
if (Symbol.dispose) LyricsLineFocus.prototype[Symbol.dispose] = LyricsLineFocus.prototype.free;

/**
 * Evaluated CD+G-aligned calm reactive backdrop parameters.
 */
export class LyricsStageBackdrop {
    static __wrap(ptr) {
        const obj = Object.create(LyricsStageBackdrop.prototype);
        obj.__wbg_ptr = ptr;
        LyricsStageBackdropFinalization.register(obj, obj.__wbg_ptr, obj);
        return obj;
    }
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        LyricsStageBackdropFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_lyricsstagebackdrop_free(ptr, 0);
    }
    /**
     * Base backdrop sRGB `[r, g, b]`.
     * @returns {Float64Array}
     */
    get baseRgb() {
        const ret = wasm.lyricsstagebackdrop_base_rgb(this.__wbg_ptr);
        var v1 = getArrayF64FromWasm0(ret[0], ret[1]).slice();
        wasm.__wbindgen_free(ret[0], ret[1] * 8, 8);
        return v1;
    }
    /**
     * Primary glow center `[x, y]`.
     * @returns {Float64Array}
     */
    get primaryCenter() {
        const ret = wasm.lyricsstagebackdrop_primary_center(this.__wbg_ptr);
        var v1 = getArrayF64FromWasm0(ret[0], ret[1]).slice();
        wasm.__wbindgen_free(ret[0], ret[1] * 8, 8);
        return v1;
    }
    /**
     * Primary glow sRGB `[r, g, b]`.
     * @returns {Float64Array}
     */
    get primaryGlowRgb() {
        const ret = wasm.lyricsstagebackdrop_primary_glow_rgb(this.__wbg_ptr);
        var v1 = getArrayF64FromWasm0(ret[0], ret[1]).slice();
        wasm.__wbindgen_free(ret[0], ret[1] * 8, 8);
        return v1;
    }
    /**
     * Primary glow radius.
     * @returns {number}
     */
    get primaryRadius() {
        const ret = wasm.lyricsstagebackdrop_primary_radius(this.__wbg_ptr);
        return ret;
    }
    /**
     * Primary glow strength.
     * @returns {number}
     */
    get primaryStrength() {
        const ret = wasm.lyricsstagebackdrop_primary_strength(this.__wbg_ptr);
        return ret;
    }
    /**
     * Calm reactive pulse in `[0, 1]`.
     * @returns {number}
     */
    get reactivePulse() {
        const ret = wasm.lyricsstagebackdrop_reactive_pulse(this.__wbg_ptr);
        return ret;
    }
    /**
     * Secondary glow center `[x, y]`.
     * @returns {Float64Array}
     */
    get secondaryCenter() {
        const ret = wasm.lyricsstagebackdrop_secondary_center(this.__wbg_ptr);
        var v1 = getArrayF64FromWasm0(ret[0], ret[1]).slice();
        wasm.__wbindgen_free(ret[0], ret[1] * 8, 8);
        return v1;
    }
    /**
     * Secondary glow sRGB `[r, g, b]`.
     * @returns {Float64Array}
     */
    get secondaryGlowRgb() {
        const ret = wasm.lyricsstagebackdrop_secondary_glow_rgb(this.__wbg_ptr);
        var v1 = getArrayF64FromWasm0(ret[0], ret[1]).slice();
        wasm.__wbindgen_free(ret[0], ret[1] * 8, 8);
        return v1;
    }
    /**
     * Secondary glow radius.
     * @returns {number}
     */
    get secondaryRadius() {
        const ret = wasm.lyricsstagebackdrop_secondary_radius(this.__wbg_ptr);
        return ret;
    }
    /**
     * Secondary glow strength.
     * @returns {number}
     */
    get secondaryStrength() {
        const ret = wasm.lyricsstagebackdrop_secondary_strength(this.__wbg_ptr);
        return ret;
    }
    /**
     * Vignette strength.
     * @returns {number}
     */
    get vignetteStrength() {
        const ret = wasm.lyricsstagebackdrop_vignette_strength(this.__wbg_ptr);
        return ret;
    }
}
if (Symbol.dispose) LyricsStageBackdrop.prototype[Symbol.dispose] = LyricsStageBackdrop.prototype.free;

/**
 * Evaluated ELRC/LRC word-sweep state.
 */
export class LyricsWordSweep {
    static __wrap(ptr) {
        const obj = Object.create(LyricsWordSweep.prototype);
        obj.__wbg_ptr = ptr;
        LyricsWordSweepFinalization.register(obj, obj.__wbg_ptr, obj);
        return obj;
    }
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        LyricsWordSweepFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_lyricswordsweep_free(ptr, 0);
    }
    /**
     * Calm glow in `[0, 1]`.
     * @returns {number}
     */
    get glow() {
        const ret = wasm.lyricswordsweep_glow(this.__wbg_ptr);
        return ret;
    }
    /**
     * Active highlight envelope in `[0, 1]`.
     * @returns {number}
     */
    get highlight() {
        const ret = wasm.lyricswordsweep_highlight(this.__wbg_ptr);
        return ret;
    }
    /**
     * Whether the word is currently sweeping.
     * @returns {boolean}
     */
    get isActive() {
        const ret = wasm.lyricswordsweep_is_active(this.__wbg_ptr);
        return ret !== 0;
    }
    /**
     * Whether the word is fully sung.
     * @returns {boolean}
     */
    get isSung() {
        const ret = wasm.lyricswordsweep_is_sung(this.__wbg_ptr);
        return ret !== 0;
    }
    /**
     * Word progress in `[0, 1]`.
     * @returns {number}
     */
    get progress() {
        const ret = wasm.lyricswordsweep_progress(this.__wbg_ptr);
        return ret;
    }
}
if (Symbol.dispose) LyricsWordSweep.prototype[Symbol.dispose] = LyricsWordSweep.prototype.free;

/**
 * Configuration for [`extractPalette`].
 */
export class PaletteExtractConfig {
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        PaletteExtractConfigFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_paletteextractconfig_free(ptr, 0);
    }
    /**
     * Ambient backdrop polarity (`0` dark, `1` light, `2` auto).
     * @returns {number}
     */
    get backdropMode() {
        const ret = wasm.paletteextractconfig_backdrop_mode(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Maximum representative swatches (`1..=8`).
     * @returns {number}
     */
    get maxSwatches() {
        const ret = wasm.paletteextractconfig_max_swatches(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Minimum WCAG 2.1 contrast ratio (`1.0..=21.0`, default `4.5`).
     * @returns {number}
     */
    get minContrast() {
        const ret = wasm.paletteextractconfig_min_contrast(this.__wbg_ptr);
        return ret;
    }
    /**
     * Creates the default palette-extraction configuration (`oscillux_palette_extract_config_default`).
     */
    constructor() {
        const ret = wasm.paletteextractconfig_new();
        this.__wbg_ptr = ret;
        PaletteExtractConfigFinalization.register(this, this.__wbg_ptr, this);
        return this;
    }
    /**
     * @param {number} mode
     */
    set backdropMode(mode) {
        wasm.paletteextractconfig_set_backdrop_mode(this.__wbg_ptr, mode);
    }
    /**
     * @param {number} max_swatches
     */
    set maxSwatches(max_swatches) {
        wasm.paletteextractconfig_set_max_swatches(this.__wbg_ptr, max_swatches);
    }
    /**
     * @param {number} min_contrast
     */
    set minContrast(min_contrast) {
        wasm.paletteextractconfig_set_min_contrast(this.__wbg_ptr, min_contrast);
    }
}
if (Symbol.dispose) PaletteExtractConfig.prototype[Symbol.dispose] = PaletteExtractConfig.prototype.free;

/**
 * Configuration for Photo Ambient & Ken Burns framing.
 */
export class PhotoSlideConfig {
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        PhotoSlideConfigFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_photoslideconfig_free(ptr, 0);
    }
    /**
     * @returns {number}
     */
    get amplitude() {
        const ret = wasm.photoslideconfig_amplitude(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get beats() {
        const ret = wasm.photoslideconfig_beats(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get direction() {
        const ret = wasm.photoslideconfig_direction(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * @returns {number}
     */
    get fit() {
        const ret = wasm.photoslideconfig_fit(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * @returns {number}
     */
    get frameAspect() {
        const ret = wasm.photoslideconfig_frame_aspect(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get motion() {
        const ret = wasm.photoslideconfig_motion(this.__wbg_ptr);
        return ret;
    }
    /**
     * Creates defaults via `oscillux_photo_slide_config_default`.
     */
    constructor() {
        const ret = wasm.photoslideconfig_new();
        if (ret[2]) {
            throw takeFromExternrefTable0(ret[1]);
        }
        this.__wbg_ptr = ret[0];
        PhotoSlideConfigFinalization.register(this, this.__wbg_ptr, this);
        return this;
    }
    /**
     * @returns {number}
     */
    get orientation() {
        const ret = wasm.photoslideconfig_orientation(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * @returns {number}
     */
    get panBiasX() {
        const ret = wasm.photoslideconfig_pan_bias_x(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get panBiasY() {
        const ret = wasm.photoslideconfig_pan_bias_y(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get photoHeight() {
        const ret = wasm.photoslideconfig_photo_height(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * @returns {number}
     */
    get photoWidth() {
        const ret = wasm.photoslideconfig_photo_width(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * @returns {number}
     */
    get reduceMotion() {
        const ret = wasm.photoslideconfig_reduce_motion(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * @returns {number}
     */
    get salientX0() {
        const ret = wasm.photoslideconfig_salient_x0(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get salientX1() {
        const ret = wasm.photoslideconfig_salient_x1(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get salientY0() {
        const ret = wasm.photoslideconfig_salient_y0(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get salientY1() {
        const ret = wasm.photoslideconfig_salient_y1(this.__wbg_ptr);
        return ret;
    }
    /**
     * @param {number} value
     */
    set amplitude(value) {
        wasm.photoslideconfig_set_amplitude(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set beats(value) {
        wasm.photoslideconfig_set_beats(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set direction(value) {
        wasm.photoslideconfig_set_direction(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set fit(value) {
        wasm.photoslideconfig_set_fit(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set frameAspect(value) {
        wasm.photoslideconfig_set_frame_aspect(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set motion(value) {
        wasm.photoslideconfig_set_motion(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set orientation(value) {
        wasm.photoslideconfig_set_orientation(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set panBiasX(value) {
        wasm.photoslideconfig_set_pan_bias_x(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set panBiasY(value) {
        wasm.photoslideconfig_set_pan_bias_y(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set photoHeight(value) {
        wasm.photoslideconfig_set_photo_height(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set photoWidth(value) {
        wasm.photoslideconfig_set_photo_width(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set reduceMotion(value) {
        wasm.photoslideconfig_set_reduce_motion(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set salientX0(value) {
        wasm.photoslideconfig_set_salient_x0(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set salientX1(value) {
        wasm.photoslideconfig_set_salient_x1(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set salientY0(value) {
        wasm.photoslideconfig_set_salient_y0(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set salientY1(value) {
        wasm.photoslideconfig_set_salient_y1(this.__wbg_ptr, value);
    }
}
if (Symbol.dispose) PhotoSlideConfig.prototype[Symbol.dispose] = PhotoSlideConfig.prototype.free;

/**
 * Configuration for Photo Ambient transitions.
 */
export class PhotoTransitionConfig {
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        PhotoTransitionConfigFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_phototransitionconfig_free(ptr, 0);
    }
    /**
     * @returns {number}
     */
    get durationSeconds() {
        const ret = wasm.phototransitionconfig_duration_seconds(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get maxBlurRadius() {
        const ret = wasm.phototransitionconfig_max_blur_radius(this.__wbg_ptr);
        return ret;
    }
    /**
     * Creates defaults via `oscillux_photo_transition_config_default`.
     */
    constructor() {
        const ret = wasm.phototransitionconfig_new();
        if (ret[2]) {
            throw takeFromExternrefTable0(ret[1]);
        }
        this.__wbg_ptr = ret[0];
        PhotoTransitionConfigFinalization.register(this, this.__wbg_ptr, this);
        return this;
    }
    /**
     * @returns {number}
     */
    get reduceMotion() {
        const ret = wasm.phototransitionconfig_reduce_motion(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * @param {number} value
     */
    set durationSeconds(value) {
        wasm.phototransitionconfig_set_duration_seconds(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set maxBlurRadius(value) {
        wasm.phototransitionconfig_set_max_blur_radius(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set reduceMotion(value) {
        wasm.phototransitionconfig_set_reduce_motion(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set style(value) {
        wasm.phototransitionconfig_set_style(this.__wbg_ptr, value);
    }
    /**
     * @returns {number}
     */
    get style() {
        const ret = wasm.phototransitionconfig_style(this.__wbg_ptr);
        return ret >>> 0;
    }
}
if (Symbol.dispose) PhotoTransitionConfig.prototype[Symbol.dispose] = PhotoTransitionConfig.prototype.free;

/**
 * Evaluated Photo Ambient transition curves.
 */
export class PhotoTransitionSample {
    static __wrap(ptr) {
        const obj = Object.create(PhotoTransitionSample.prototype);
        obj.__wbg_ptr = ptr;
        PhotoTransitionSampleFinalization.register(obj, obj.__wbg_ptr, obj);
        return obj;
    }
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        PhotoTransitionSampleFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_phototransitionsample_free(ptr, 0);
    }
    /**
     * Eased progress in `[0, 1]`.
     * @returns {number}
     */
    get easedProgress() {
        const ret = wasm.phototransitionsample_eased_progress(this.__wbg_ptr);
        return ret;
    }
    /**
     * Effective duration in seconds.
     * @returns {number}
     */
    get effectiveDurationSeconds() {
        const ret = wasm.phototransitionsample_effective_duration_seconds(this.__wbg_ptr);
        return ret;
    }
    /**
     * Effective transition style after `reduceMotion`.
     * @returns {number}
     */
    get effectiveStyle() {
        const ret = wasm.phototransitionsample_effective_style(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Incoming normalized blur radius.
     * @returns {number}
     */
    get incomingBlur() {
        const ret = wasm.phototransitionsample_incoming_blur(this.__wbg_ptr);
        return ret;
    }
    /**
     * Incoming slide opacity.
     * @returns {number}
     */
    get incomingOpacity() {
        const ret = wasm.phototransitionsample_incoming_opacity(this.__wbg_ptr);
        return ret;
    }
    /**
     * Iris aperture progress.
     * @returns {number}
     */
    get irisProgress() {
        const ret = wasm.phototransitionsample_iris_progress(this.__wbg_ptr);
        return ret;
    }
    /**
     * Outgoing normalized blur radius.
     * @returns {number}
     */
    get outgoingBlur() {
        const ret = wasm.phototransitionsample_outgoing_blur(this.__wbg_ptr);
        return ret;
    }
    /**
     * Outgoing slide opacity.
     * @returns {number}
     */
    get outgoingOpacity() {
        const ret = wasm.phototransitionsample_outgoing_opacity(this.__wbg_ptr);
        return ret;
    }
    /**
     * Light-sweep glow intensity.
     * @returns {number}
     */
    get sweepGlow() {
        const ret = wasm.phototransitionsample_sweep_glow(this.__wbg_ptr);
        return ret;
    }
    /**
     * Light-sweep position.
     * @returns {number}
     */
    get sweepPosition() {
        const ret = wasm.phototransitionsample_sweep_position(this.__wbg_ptr);
        return ret;
    }
}
if (Symbol.dispose) PhotoTransitionSample.prototype[Symbol.dispose] = PhotoTransitionSample.prototype.free;

/**
 * Evaluated Ken Burns window in display photo UV `[0, 1]^2`.
 */
export class PhotoWindow {
    static __wrap(ptr) {
        const obj = Object.create(PhotoWindow.prototype);
        obj.__wbg_ptr = ptr;
        PhotoWindowFinalization.register(obj, obj.__wbg_ptr, obj);
        return obj;
    }
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        PhotoWindowFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_photowindow_free(ptr, 0);
    }
    /**
     * Window center X.
     * @returns {number}
     */
    get centerX() {
        const ret = wasm.photowindow_center_x(this.__wbg_ptr);
        return ret;
    }
    /**
     * Window center Y.
     * @returns {number}
     */
    get centerY() {
        const ret = wasm.photowindow_center_y(this.__wbg_ptr);
        return ret;
    }
    /**
     * Salient focal point X in viewport `[0, 1]`.
     * @returns {number}
     */
    get focusX() {
        const ret = wasm.photowindow_focus_x(this.__wbg_ptr);
        return ret;
    }
    /**
     * Salient focal point Y in viewport `[0, 1]`.
     * @returns {number}
     */
    get focusY() {
        const ret = wasm.photowindow_focus_y(this.__wbg_ptr);
        return ret;
    }
    /**
     * Window half-height.
     * @returns {number}
     */
    get halfH() {
        const ret = wasm.photowindow_half_h(this.__wbg_ptr);
        return ret;
    }
    /**
     * Window half-width.
     * @returns {number}
     */
    get halfW() {
        const ret = wasm.photowindow_half_w(this.__wbg_ptr);
        return ret;
    }
    /**
     * Effective Ken Burns path progress in `[0, 1]`.
     * @returns {number}
     */
    get pathProgress() {
        const ret = wasm.photowindow_path_progress(this.__wbg_ptr);
        return ret;
    }
    /**
     * Effective zoom factor.
     * @returns {number}
     */
    get zoom() {
        const ret = wasm.photowindow_zoom(this.__wbg_ptr);
        return ret;
    }
}
if (Symbol.dispose) PhotoWindow.prototype[Symbol.dispose] = PhotoWindow.prototype.free;

/**
 * Configuration for Oscillux Sweet Fades (`OscilluxSweetFadeConfig`).
 */
export class SweetFadeConfig {
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        SweetFadeConfigFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_sweetfadeconfig_free(ptr, 0);
    }
    /**
     * When `true`, forces a seamless gapless bypass for consecutive album tracks.
     * @returns {boolean}
     */
    get consecutiveAlbumTracks() {
        const ret = wasm.sweetfadeconfig_consecutive_album_tracks(this.__wbg_ptr);
        return ret !== 0;
    }
    /**
     * @returns {number}
     */
    get curve() {
        const ret = wasm.sweetfadeconfig_curve(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Whether to apply LUFS loudness matching.
     * @returns {boolean}
     */
    get matchLoudness() {
        const ret = wasm.sweetfadeconfig_match_loudness(this.__wbg_ptr);
        return ret !== 0;
    }
    /**
     * @returns {number}
     */
    get maxGainDb() {
        const ret = wasm.sweetfadeconfig_max_gain_db(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get maxOverlapMs() {
        const ret = wasm.sweetfadeconfig_max_overlap_ms(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get maxTruePeakDbtp() {
        const ret = wasm.sweetfadeconfig_max_true_peak_dbtp(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get minGainDb() {
        const ret = wasm.sweetfadeconfig_min_gain_db(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get minOverlapMs() {
        const ret = wasm.sweetfadeconfig_min_overlap_ms(this.__wbg_ptr);
        return ret;
    }
    /**
     * Creates defaults via `oscillux_sweet_fade_config_default`.
     */
    constructor() {
        const ret = wasm.sweetfadeconfig_new();
        if (ret[2]) {
            throw takeFromExternrefTable0(ret[1]);
        }
        this.__wbg_ptr = ret[0];
        SweetFadeConfigFinalization.register(this, this.__wbg_ptr, this);
        return this;
    }
    /**
     * @param {boolean} value
     */
    set consecutiveAlbumTracks(value) {
        wasm.sweetfadeconfig_set_consecutive_album_tracks(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set curve(value) {
        wasm.sweetfadeconfig_set_curve(this.__wbg_ptr, value);
    }
    /**
     * @param {boolean} value
     */
    set matchLoudness(value) {
        wasm.sweetfadeconfig_set_match_loudness(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set maxGainDb(value) {
        wasm.sweetfadeconfig_set_max_gain_db(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set maxOverlapMs(value) {
        wasm.sweetfadeconfig_set_max_overlap_ms(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set maxTruePeakDbtp(value) {
        wasm.sweetfadeconfig_set_max_true_peak_dbtp(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set minGainDb(value) {
        wasm.sweetfadeconfig_set_min_gain_db(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set minOverlapMs(value) {
        wasm.sweetfadeconfig_set_min_overlap_ms(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set silenceThresholdDb(value) {
        wasm.sweetfadeconfig_set_silence_threshold_db(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set targetLufs(value) {
        wasm.sweetfadeconfig_set_target_lufs(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set targetOverlapMs(value) {
        wasm.sweetfadeconfig_set_target_overlap_ms(this.__wbg_ptr, value);
    }
    /**
     * @returns {number}
     */
    get silenceThresholdDb() {
        const ret = wasm.sweetfadeconfig_silence_threshold_db(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get targetLufs() {
        const ret = wasm.sweetfadeconfig_target_lufs(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get targetOverlapMs() {
        const ret = wasm.sweetfadeconfig_target_overlap_ms(this.__wbg_ptr);
        return ret;
    }
}
if (Symbol.dispose) SweetFadeConfig.prototype[Symbol.dispose] = SweetFadeConfig.prototype.free;

/**
 * Crossfade gain curve shape (`OSCILLUX_SWEET_FADE_CURVE_*`).
 * @enum {0 | 1 | 2}
 */
export const SweetFadeCurve = Object.freeze({
    EqualPower: 0, "0": "EqualPower",
    Linear: 1, "1": "Linear",
    SCurve: 2, "2": "SCurve",
});

/**
 * Instantaneous loudness-matched crossfade gain pair (`OscilluxSweetFadeGains`).
 */
export class SweetFadeGains {
    static __wrap(ptr) {
        const obj = Object.create(SweetFadeGains.prototype);
        obj.__wbg_ptr = ptr;
        SweetFadeGainsFinalization.register(obj, obj.__wbg_ptr, obj);
        return obj;
    }
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        SweetFadeGainsFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_sweetfadegains_free(ptr, 0);
    }
    /**
     * Incoming track linear gain multiplier.
     * @returns {number}
     */
    get inGain() {
        const ret = wasm.sweetfadegains_in_gain(this.__wbg_ptr);
        return ret;
    }
    /**
     * Outgoing track linear gain multiplier.
     * @returns {number}
     */
    get outGain() {
        const ret = wasm.sweetfadegains_out_gain(this.__wbg_ptr);
        return ret;
    }
}
if (Symbol.dispose) SweetFadeGains.prototype[Symbol.dispose] = SweetFadeGains.prototype.free;

/**
 * Planned crossfade or gapless-album bypass schedule (`OscilluxSweetFadePlan`).
 */
export class SweetFadePlan {
    static __wrap(ptr) {
        const obj = Object.create(SweetFadePlan.prototype);
        obj.__wbg_ptr = ptr;
        SweetFadePlanFinalization.register(obj, obj.__wbg_ptr, obj);
        return obj;
    }
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        SweetFadePlanFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_sweetfadeplan_free(ptr, 0);
    }
    /**
     * Curve identifier (`SweetFadeCurve`).
     * @returns {number}
     */
    get curve() {
        const ret = wasm.sweetfadeplan_curve(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Evaluates loudness-matched crossfade gains at normalized progress in `[0, 1]`
     * (`oscillux_sweet_fade_eval_gains`).
     * @param {number} progress
     * @returns {SweetFadeGains}
     */
    evalGains(progress) {
        const ret = wasm.sweetfadeplan_evalGains(this.__wbg_ptr, progress);
        if (ret[2]) {
            throw takeFromExternrefTable0(ret[1]);
        }
        return SweetFadeGains.__wrap(ret[0]);
    }
    /**
     * Detected natural intro ramp duration of the incoming track in milliseconds.
     * @returns {number}
     */
    get inFadeMs() {
        const ret = wasm.sweetfadeplan_in_fade_ms(this.__wbg_ptr);
        return ret;
    }
    /**
     * Loudness-matched linear gain multiplier for the incoming track.
     * @returns {number}
     */
    get inGain() {
        const ret = wasm.sweetfadeplan_in_gain(this.__wbg_ptr);
        return ret;
    }
    /**
     * Whether `consecutiveAlbumTracks` forced a gapless bypass.
     * @returns {boolean}
     */
    get isGaplessBypass() {
        const ret = wasm.sweetfadeplan_is_gapless_bypass(this.__wbg_ptr);
        return ret !== 0;
    }
    /**
     * Detected natural fade-out ramp duration of the outgoing track in milliseconds.
     * @returns {number}
     */
    get outFadeMs() {
        const ret = wasm.sweetfadeplan_out_fade_ms(this.__wbg_ptr);
        return ret;
    }
    /**
     * Loudness-matched linear gain multiplier for the outgoing track.
     * @returns {number}
     */
    get outGain() {
        const ret = wasm.sweetfadeplan_out_gain(this.__wbg_ptr);
        return ret;
    }
    /**
     * Media timestamp in the outgoing track (ms) where the incoming track begins.
     * @returns {number}
     */
    get outStartMs() {
        const ret = wasm.sweetfadeplan_out_start_ms(this.__wbg_ptr);
        return ret;
    }
    /**
     * Crossfade overlap duration in milliseconds (`0` for gapless bypass).
     * @returns {number}
     */
    get overlapMs() {
        const ret = wasm.sweetfadeplan_overlap_ms(this.__wbg_ptr);
        return ret;
    }
    /**
     * Leading silence trimmed from the incoming track in milliseconds.
     * @returns {number}
     */
    get trimInMs() {
        const ret = wasm.sweetfadeplan_trim_in_ms(this.__wbg_ptr);
        return ret;
    }
    /**
     * Trailing silence trimmed from the outgoing track in milliseconds.
     * @returns {number}
     */
    get trimOutMs() {
        const ret = wasm.sweetfadeplan_trim_out_ms(this.__wbg_ptr);
        return ret;
    }
}
if (Symbol.dispose) SweetFadePlan.prototype[Symbol.dispose] = SweetFadePlan.prototype.free;

/**
 * Per-track metadata for Sweet Fades planning (`OscilluxSweetFadeTrack`).
 */
export class SweetFadeTrack {
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        SweetFadeTrackFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_sweetfadetrack_free(ptr, 0);
    }
    /**
     * @returns {number}
     */
    get durationMs() {
        const ret = wasm.sweetfadetrack_duration_ms(this.__wbg_ptr);
        return ret;
    }
    /**
     * @returns {number}
     */
    get integratedLufs() {
        const ret = wasm.sweetfadetrack_integrated_lufs(this.__wbg_ptr);
        return ret;
    }
    /**
     * Creates a track metadata record for `sweetFadePlan`.
     * @param {number} durationMs
     * @param {number} integratedLufs
     * @param {number} truePeakLinear
     */
    constructor(durationMs, integratedLufs, truePeakLinear) {
        const ret = wasm.sweetfadetrack_new(durationMs, integratedLufs, truePeakLinear);
        this.__wbg_ptr = ret;
        SweetFadeTrackFinalization.register(this, this.__wbg_ptr, this);
        return this;
    }
    /**
     * @param {number} value
     */
    set durationMs(value) {
        wasm.sweetfadetrack_set_duration_ms(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set integratedLufs(value) {
        wasm.sweetfadetrack_set_integrated_lufs(this.__wbg_ptr, value);
    }
    /**
     * @param {number} value
     */
    set truePeakLinear(value) {
        wasm.sweetfadetrack_set_true_peak_linear(this.__wbg_ptr, value);
    }
    /**
     * @returns {number}
     */
    get truePeakLinear() {
        const ret = wasm.sweetfadetrack_true_peak_linear(this.__wbg_ptr);
        return ret;
    }
}
if (Symbol.dispose) SweetFadeTrack.prototype[Symbol.dispose] = SweetFadeTrack.prototype.free;

/**
 * Streaming audio waveform accumulator (`OscilluxWaveform`) with preallocated bucket output.
 */
export class Waveform {
    __destroy_into_raw() {
        const ptr = this.__wbg_ptr;
        this.__wbg_ptr = 0;
        WaveformFinalization.unregister(this);
        return ptr;
    }
    free() {
        const ptr = this.__destroy_into_raw();
        wasm.__wbg_waveform_free(ptr, 0);
    }
    /**
     * Number of active (`peak > 0`) buckets in the finalized summary.
     * @returns {number}
     */
    get activeBuckets() {
        const ret = wasm.waveform_active_buckets(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Peak amplitude of bucket `index`.
     * @param {number} index
     * @returns {number}
     */
    bucketPeak(index) {
        const ret = wasm.waveform_bucketPeak(this.__wbg_ptr, index);
        if (ret[2]) {
            throw takeFromExternrefTable0(ret[1]);
        }
        return ret[0];
    }
    /**
     * RMS amplitude of bucket `index`.
     * @param {number} index
     * @returns {number}
     */
    bucketRms(index) {
        const ret = wasm.waveform_bucketRms(this.__wbg_ptr, index);
        if (ret[2]) {
            throw takeFromExternrefTable0(ret[1]);
        }
        return ret[0];
    }
    /**
     * Number of buckets in the buffer.
     * @returns {number}
     */
    get bucketCount() {
        const ret = wasm.waveform_bucket_count(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Byte offset in wasm memory of `[peak0, rms0, peak1, rms1, ...]` (`Float32Array`).
     * @returns {number}
     */
    bucketsPtr() {
        const ret = wasm.waveform_bucketsPtr(this.__wbg_ptr);
        return ret >>> 0;
    }
    /**
     * Finalizes the stream into the preallocated bucket buffer (`bucketsPtr`) and summary.
     * @returns {number}
     */
    finish() {
        const ret = wasm.waveform_finish(this.__wbg_ptr);
        return ret;
    }
    /**
     * Total frames processed in the finalized summary.
     * @returns {number}
     */
    get frameCount() {
        const ret = wasm.waveform_frame_count(this.__wbg_ptr);
        return ret;
    }
    /**
     * Creates a streaming waveform accumulator targeting `bucketCount` buckets over `totalFrames`
     * PCM frames (`oscillux_waveform_create`).
     * @param {number} totalFrames
     * @param {number} channels
     * @param {number} bucketCount
     */
    constructor(totalFrames, channels, bucketCount) {
        const ret = wasm.waveform_new(totalFrames, channels, bucketCount);
        if (ret[2]) {
            throw takeFromExternrefTable0(ret[1]);
        }
        this.__wbg_ptr = ret[0];
        WaveformFinalization.register(this, this.__wbg_ptr, this);
        return this;
    }
    /**
     * Normalizes the finalized buckets in place so the peak becomes `1.0`, returning the scale.
     * @returns {number}
     */
    normalize() {
        const ret = wasm.waveform_normalize(this.__wbg_ptr);
        return ret;
    }
    /**
     * Global peak amplitude from the finalized summary.
     * @returns {number}
     */
    get peak() {
        const ret = wasm.waveform_peak(this.__wbg_ptr);
        return ret;
    }
    /**
     * Feeds interleaved int16 PCM samples; returns a status.
     * @param {Int16Array | number[]} samples
     * @returns {number}
     */
    pushI16(samples) {
        const ptr0 = passArray16ToWasm0(samples, wasm.__wbindgen_malloc);
        const len0 = WASM_VECTOR_LEN;
        const ret = wasm.waveform_pushI16(this.__wbg_ptr, ptr0, len0);
        return ret;
    }
    /**
     * Feeds interleaved float32 PCM samples; returns a status.
     * @param {Float32Array | number[]} samples
     * @returns {number}
     */
    push(samples) {
        const ptr0 = passArrayF32ToWasm0(samples, wasm.__wbindgen_malloc);
        const len0 = WASM_VECTOR_LEN;
        const ret = wasm.waveform_push(this.__wbg_ptr, ptr0, len0);
        return ret;
    }
    /**
     * Resets the streaming waveform handle for a new stream without allocating.
     * @param {number} totalFrames
     * @param {number} channels
     * @returns {number}
     */
    reset(totalFrames, channels) {
        const ret = wasm.waveform_reset(this.__wbg_ptr, totalFrames, channels);
        return ret;
    }
    /**
     * Global RMS amplitude from the finalized summary.
     * @returns {number}
     */
    get rms() {
        const ret = wasm.waveform_rms(this.__wbg_ptr);
        return ret;
    }
}
if (Symbol.dispose) Waveform.prototype[Symbol.dispose] = Waveform.prototype.free;

/**
 * Returns `OSCILLUX_ABI_VERSION` of the linked core.
 * @returns {number}
 */
export function abiVersion() {
    const ret = wasm.abiVersion();
    return ret >>> 0;
}

/**
 * Extracts a deterministic, WCAG contrast-safe palette from RGBA8 `rgba` bytes
 * (`oscillux_palette_extract`).
 * @param {Uint8Array | number[]} rgba
 * @param {PaletteExtractConfig} config
 * @returns {ExtractedPalette}
 */
export function extractPalette(rgba, config) {
    _assertClass(config, PaletteExtractConfig);
    const ptr0 = passArray8ToWasm0(rgba, wasm.__wbindgen_malloc);
    const len0 = WASM_VECTOR_LEN;
    const ret = wasm.extractPalette(ptr0, len0, config.__wbg_ptr);
    if (ret[2]) {
        throw takeFromExternrefTable0(ret[1]);
    }
    return ExtractedPalette.__wrap(ret[0]);
}

/**
 * Evaluates line focus, glow, and dim state (`oscillux_lyrics_line_focus`).
 * @param {number} now_ms
 * @param {number} start_ms
 * @param {number} end_ms
 * @param {number} line_offset
 * @param {boolean} reduce_motion
 * @returns {LyricsLineFocus}
 */
export function lyricsLineFocus(now_ms, start_ms, end_ms, line_offset, reduce_motion) {
    const ret = wasm.lyricsLineFocus(now_ms, start_ms, end_ms, line_offset, reduce_motion);
    if (ret[2]) {
        throw takeFromExternrefTable0(ret[1]);
    }
    return LyricsLineFocus.__wrap(ret[0]);
}

/**
 * Evaluates calm reactive stage backdrop parameters (`oscillux_lyrics_stage_backdrop`).
 * @param {number} stage_r
 * @param {number} stage_g
 * @param {number} stage_b
 * @param {number} now_ms
 * @param {number} aspect
 * @param {number} amplitude
 * @param {number} bass
 * @param {number} beat_phase
 * @param {boolean} is_playing
 * @param {boolean} reduce_motion
 * @returns {LyricsStageBackdrop}
 */
export function lyricsStageBackdrop(stage_r, stage_g, stage_b, now_ms, aspect, amplitude, bass, beat_phase, is_playing, reduce_motion) {
    const ret = wasm.lyricsStageBackdrop(stage_r, stage_g, stage_b, now_ms, aspect, amplitude, bass, beat_phase, is_playing, reduce_motion);
    if (ret[2]) {
        throw takeFromExternrefTable0(ret[1]);
    }
    return LyricsStageBackdrop.__wrap(ret[0]);
}

/**
 * Evaluates word-sweep progress (`oscillux_lyrics_word_sweep`).
 * @param {number} now_ms
 * @param {number} start_ms
 * @param {number} end_ms
 * @param {number} edge_softness
 * @param {boolean} reduce_motion
 * @returns {LyricsWordSweep}
 */
export function lyricsWordSweep(now_ms, start_ms, end_ms, edge_softness, reduce_motion) {
    const ret = wasm.lyricsWordSweep(now_ms, start_ms, end_ms, edge_softness, reduce_motion);
    if (ret[2]) {
        throw takeFromExternrefTable0(ret[1]);
    }
    return LyricsWordSweep.__wrap(ret[0]);
}

/**
 * WCAG 2.1 contrast ratio (`1.0..=21.0`) between two `0xRRGGBB` colours
 * (`oscillux_palette_contrast_ratio`).
 * @param {number} aRgb24
 * @param {number} bRgb24
 * @returns {number}
 */
export function paletteContrastRatio(aRgb24, bRgb24) {
    const ret = wasm.paletteContrastRatio(aRgb24, bRgb24);
    return ret;
}

/**
 * Computes display aspect ratio (`oscillux_photo_display_aspect`).
 * @param {number} orientation
 * @param {number} raw_width
 * @param {number} raw_height
 * @returns {number}
 */
export function photoDisplayAspect(orientation, raw_width, raw_height) {
    const ret = wasm.photoDisplayAspect(orientation, raw_width, raw_height);
    if (ret[2]) {
        throw takeFromExternrefTable0(ret[1]);
    }
    return ret[0];
}

/**
 * Evaluates photo transition curves (`oscillux_photo_evaluate_transition`).
 * @param {PhotoTransitionConfig} config
 * @param {number} raw_progress
 * @returns {PhotoTransitionSample}
 */
export function photoEvaluateTransition(config, raw_progress) {
    _assertClass(config, PhotoTransitionConfig);
    const ret = wasm.photoEvaluateTransition(config.__wbg_ptr, raw_progress);
    if (ret[2]) {
        throw takeFromExternrefTable0(ret[1]);
    }
    return PhotoTransitionSample.__wrap(ret[0]);
}

/**
 * Evaluates the Ken Burns window (`oscillux_photo_evaluate_window`).
 * @param {PhotoSlideConfig} config
 * @param {number} progress
 * @param {number} beat_phase
 * @returns {PhotoWindow}
 */
export function photoEvaluateWindow(config, progress, beat_phase) {
    _assertClass(config, PhotoSlideConfig);
    const ret = wasm.photoEvaluateWindow(config.__wbg_ptr, progress, beat_phase);
    if (ret[2]) {
        throw takeFromExternrefTable0(ret[1]);
    }
    return PhotoWindow.__wrap(ret[0]);
}

/**
 * Short English description of a status code (0 ok, -1 null, -2 invalid argument, -3 panic).
 * @param {number} status
 * @returns {string}
 */
export function statusString(status) {
    let deferred1_0;
    let deferred1_1;
    try {
        const ret = wasm.statusString(status);
        deferred1_0 = ret[0];
        deferred1_1 = ret[1];
        return getStringFromWasm0(ret[0], ret[1]);
    } finally {
        wasm.__wbindgen_free(deferred1_0, deferred1_1, 1);
    }
}

/**
 * Plans a smart crossfade or gapless-album bypass from track metadata and flat `[peak, rms, ...]`
 * waveform buckets (`oscillux_sweet_fade_plan`).
 * @param {SweetFadeConfig} config
 * @param {SweetFadeTrack} outgoing
 * @param {Float32Array | number[]} outBucketsFlat
 * @param {SweetFadeTrack} incoming
 * @param {Float32Array | number[]} inBucketsFlat
 * @returns {SweetFadePlan}
 */
export function sweetFadePlan(config, outgoing, outBucketsFlat, incoming, inBucketsFlat) {
    _assertClass(config, SweetFadeConfig);
    _assertClass(outgoing, SweetFadeTrack);
    _assertClass(incoming, SweetFadeTrack);
    let ptr0, len0, ptr1, len1;
    try {
        ptr0 = passArrayF32ToWasm0(outBucketsFlat, wasm.__wbindgen_malloc);
        len0 = WASM_VECTOR_LEN;
        ptr1 = passArrayF32ToWasm0(inBucketsFlat, wasm.__wbindgen_malloc);
        len1 = WASM_VECTOR_LEN;
    } catch (e) {
        if (ptr1) { wasm.__wbindgen_free(ptr1, len1 * 4, 4); }
        if (ptr0) { wasm.__wbindgen_free(ptr0, len0 * 4, 4); }
        throw e;
    }
    const ret = wasm.sweetFadePlan(config.__wbg_ptr, outgoing.__wbg_ptr, ptr0, len0, incoming.__wbg_ptr, ptr1, len1);
    if (ret[2]) {
        throw takeFromExternrefTable0(ret[1]);
    }
    return SweetFadePlan.__wrap(ret[0]);
}

/**
 * Release version of the linked core, packed as `major << 16 | minor << 8 | patch`.
 * @returns {number}
 */
export function version() {
    const ret = wasm.version();
    return ret >>> 0;
}

/**
 * The wasm memory every `*Ptr()` offset refers to. Obtain views after constructing adapters
 * and recreate them after any memory growth.
 * @returns {WebAssembly.Memory}
 */
export function wasmMemory() {
    const ret = wasm.wasmMemory();
    return ret;
}

/**
 * One-shot float32 PCM waveform envelope: returns flat `[peak0, rms0, ...]`
 * (`oscillux_waveform_compute_f32`).
 * @param {Float32Array | number[]} samples
 * @param {number} channels
 * @param {number} bucketCount
 * @returns {Float32Array}
 */
export function waveformCompute(samples, channels, bucketCount) {
    const val2 = +channels;
    const val3 = +bucketCount;
    const ptr0 = passArrayF32ToWasm0(samples, wasm.__wbindgen_malloc);
    const len0 = WASM_VECTOR_LEN;
    const ret = wasm.waveformCompute(ptr0, len0, val2, val3);
    if (ret[3]) {
        throw takeFromExternrefTable0(ret[2]);
    }
    var v4 = getArrayF32FromWasm0(ret[0], ret[1]).slice();
    wasm.__wbindgen_free(ret[0], ret[1] * 4, 4);
    return v4;
}

/**
 * One-shot int16 PCM waveform envelope: returns flat `[peak0, rms0, ...]`
 * (`oscillux_waveform_compute_i16`).
 * @param {Int16Array | number[]} samples
 * @param {number} channels
 * @param {number} bucketCount
 * @returns {Float32Array}
 */
export function waveformComputeI16(samples, channels, bucketCount) {
    const val2 = +channels;
    const val3 = +bucketCount;
    const ptr0 = passArray16ToWasm0(samples, wasm.__wbindgen_malloc);
    const len0 = WASM_VECTOR_LEN;
    const ret = wasm.waveformComputeI16(ptr0, len0, val2, val3);
    if (ret[3]) {
        throw takeFromExternrefTable0(ret[2]);
    }
    var v4 = getArrayF32FromWasm0(ret[0], ret[1]).slice();
    wasm.__wbindgen_free(ret[0], ret[1] * 4, 4);
    return v4;
}

/**
 * Maps flat `[startSec0, endSec0, kind0, ...]` markers onto `bucketCount` buckets over
 * `durationSeconds`; returns flat `[startBucket, endBucket, kind, valid, startNorm, endNorm, ...]`
 * (`oscillux_waveform_map_markers`).
 * @param {Float64Array | number[]} markersFlat
 * @param {number} durationSeconds
 * @param {number} bucketCount
 * @returns {Float64Array}
 */
export function waveformMapMarkers(markersFlat, durationSeconds, bucketCount) {
    const val2 = +durationSeconds;
    const val3 = +bucketCount;
    const ptr0 = passArrayF64ToWasm0(markersFlat, wasm.__wbindgen_malloc);
    const len0 = WASM_VECTOR_LEN;
    const ret = wasm.waveformMapMarkers(ptr0, len0, val2, val3);
    if (ret[3]) {
        throw takeFromExternrefTable0(ret[2]);
    }
    var v4 = getArrayF64FromWasm0(ret[0], ret[1]).slice();
    wasm.__wbindgen_free(ret[0], ret[1] * 8, 8);
    return v4;
}

/**
 * Resamples flat `[peak0, rms0, ...]` buckets into `dstBucketCount` buckets
 * (`oscillux_waveform_resample`).
 * @param {Float32Array | number[]} srcFlat
 * @param {number} dstBucketCount
 * @returns {Float32Array}
 */
export function waveformResample(srcFlat, dstBucketCount) {
    const val2 = +dstBucketCount;
    const ptr0 = passArrayF32ToWasm0(srcFlat, wasm.__wbindgen_malloc);
    const len0 = WASM_VECTOR_LEN;
    const ret = wasm.waveformResample(ptr0, len0, val2);
    if (ret[3]) {
        throw takeFromExternrefTable0(ret[2]);
    }
    var v3 = getArrayF32FromWasm0(ret[0], ret[1]).slice();
    wasm.__wbindgen_free(ret[0], ret[1] * 4, 4);
    return v3;
}
function __wbg_get_imports() {
    const import0 = {
        __proto__: null,
        __wbg_Error_208446807d0d1e30: function(arg0, arg1) {
            const ret = Error(getStringFromWasm0(arg0, arg1));
            return ret;
        },
        __wbg___wbindgen_memory_17a1178bc3328ea3: function() {
            const ret = wasm.memory;
            return ret;
        },
        __wbg___wbindgen_throw_4c88d8bf264fd984: function(arg0, arg1) {
            throw new Error(getStringFromWasm0(arg0, arg1));
        },
        __wbindgen_init_externref_table: function() {
            const table = wasm.__wbindgen_externrefs;
            table.set(0, undefined);
            table.set(1024, undefined);
            table.set(1025, null);
            table.set(1026, true);
            table.set(1027, false);
        },
    };
    return {
        __proto__: null,
        "./media_bg.js": import0,
    };
}

const ExtractedPaletteFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_extractedpalette_free(ptr, 1));
const LyricsLineFocusFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_lyricslinefocus_free(ptr, 1));
const LyricsStageBackdropFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_lyricsstagebackdrop_free(ptr, 1));
const LyricsWordSweepFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_lyricswordsweep_free(ptr, 1));
const PaletteExtractConfigFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_paletteextractconfig_free(ptr, 1));
const PhotoSlideConfigFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_photoslideconfig_free(ptr, 1));
const PhotoTransitionConfigFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_phototransitionconfig_free(ptr, 1));
const PhotoTransitionSampleFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_phototransitionsample_free(ptr, 1));
const PhotoWindowFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_photowindow_free(ptr, 1));
const SweetFadeConfigFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_sweetfadeconfig_free(ptr, 1));
const SweetFadeGainsFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_sweetfadegains_free(ptr, 1));
const SweetFadePlanFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_sweetfadeplan_free(ptr, 1));
const SweetFadeTrackFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_sweetfadetrack_free(ptr, 1));
const WaveformFinalization = (typeof FinalizationRegistry === 'undefined')
    ? { register: () => {}, unregister: () => {} }
    : new FinalizationRegistry(ptr => wasm.__wbg_waveform_free(ptr, 1));

function _assertClass(instance, klass) {
    if (!(instance instanceof klass)) {
        throw new Error(`expected instance of ${klass.name}`);
    }
}

function getArrayF32FromWasm0(ptr, len) {
    ptr = ptr >>> 0;
    return getFloat32ArrayMemory0().subarray(ptr / 4, ptr / 4 + len);
}

function getArrayF64FromWasm0(ptr, len) {
    ptr = ptr >>> 0;
    return getFloat64ArrayMemory0().subarray(ptr / 8, ptr / 8 + len);
}

let cachedFloat32ArrayMemory0 = null;
function getFloat32ArrayMemory0() {
    if (cachedFloat32ArrayMemory0 === null || cachedFloat32ArrayMemory0.byteLength === 0) {
        cachedFloat32ArrayMemory0 = new Float32Array(wasm.memory.buffer);
    }
    return cachedFloat32ArrayMemory0;
}

let cachedFloat64ArrayMemory0 = null;
function getFloat64ArrayMemory0() {
    if (cachedFloat64ArrayMemory0 === null || cachedFloat64ArrayMemory0.byteLength === 0) {
        cachedFloat64ArrayMemory0 = new Float64Array(wasm.memory.buffer);
    }
    return cachedFloat64ArrayMemory0;
}

function getStringFromWasm0(ptr, len) {
    ptr = ptr >>> 0;
    return decodeText(getUint8ArrayMemory0().subarray(ptr, ptr + len));
}

let cachedUint16ArrayMemory0 = null;
function getUint16ArrayMemory0() {
    if (cachedUint16ArrayMemory0 === null || cachedUint16ArrayMemory0.byteLength === 0) {
        cachedUint16ArrayMemory0 = new Uint16Array(wasm.memory.buffer);
    }
    return cachedUint16ArrayMemory0;
}

let cachedUint8ArrayMemory0 = null;
function getUint8ArrayMemory0() {
    if (cachedUint8ArrayMemory0 === null || cachedUint8ArrayMemory0.byteLength === 0) {
        cachedUint8ArrayMemory0 = new Uint8Array(wasm.memory.buffer);
    }
    return cachedUint8ArrayMemory0;
}

function passArray16ToWasm0(arg, malloc) {
    const ptr = malloc(arg.length * 2, 2) >>> 0;
    getUint16ArrayMemory0().set(arg, ptr / 2);
    WASM_VECTOR_LEN = arg.length;
    return ptr;
}

function passArray8ToWasm0(arg, malloc) {
    const ptr = malloc(arg.length * 1, 1) >>> 0;
    getUint8ArrayMemory0().set(arg, ptr / 1);
    WASM_VECTOR_LEN = arg.length;
    return ptr;
}

function passArrayF32ToWasm0(arg, malloc) {
    const ptr = malloc(arg.length * 4, 4) >>> 0;
    getFloat32ArrayMemory0().set(arg, ptr / 4);
    WASM_VECTOR_LEN = arg.length;
    return ptr;
}

function passArrayF64ToWasm0(arg, malloc) {
    const ptr = malloc(arg.length * 8, 8) >>> 0;
    getFloat64ArrayMemory0().set(arg, ptr / 8);
    WASM_VECTOR_LEN = arg.length;
    return ptr;
}

function takeFromExternrefTable0(idx) {
    const value = wasm.__wbindgen_externrefs.get(idx);
    wasm.__externref_table_dealloc(idx);
    return value;
}

let cachedTextDecoder = new TextDecoder('utf-8', { ignoreBOM: true });
cachedTextDecoder.decode();
const MAX_SAFARI_DECODE_BYTES = 2146435072;
let numBytesDecoded = 0;
function decodeText(bytes) {
    numBytesDecoded += bytes.length;
    if (numBytesDecoded >= MAX_SAFARI_DECODE_BYTES) {
        cachedTextDecoder = new TextDecoder('utf-8', { ignoreBOM: true });
        cachedTextDecoder.decode();
        numBytesDecoded = bytes.length;
    }
    return cachedTextDecoder.decode(bytes);
}

let WASM_VECTOR_LEN = 0;

let wasmModule, wasmInstance, wasm;
function __wbg_finalize_init(instance, module) {
    wasmInstance = instance;
    wasm = instance.exports;
    wasmModule = module;
    cachedFloat32ArrayMemory0 = null;
    cachedFloat64ArrayMemory0 = null;
    cachedUint16ArrayMemory0 = null;
    cachedUint8ArrayMemory0 = null;
    wasm.__wbindgen_start();
    return wasm;
}

async function __wbg_load(module, imports) {
    if (typeof Response === 'function' && module instanceof Response) {
        if (!module.ok) {
            throw new Error(`failed to fetch Wasm: ${module.status} ${module.statusText} fetching '${module.url}'`);
        }

        if (typeof WebAssembly.instantiateStreaming === 'function') {
            try {
                return await WebAssembly.instantiateStreaming(module, imports);
            } catch (e) {
                const validResponse = expectedResponseType(module.type);

                if (validResponse && module.headers.get('Content-Type') !== 'application/wasm') {
                    console.warn("`WebAssembly.instantiateStreaming` failed because your server does not serve Wasm with `application/wasm` MIME type. Falling back to `WebAssembly.instantiate` which is slower. Original error:\n", e);

                } else { throw e; }
            }
        }

        const bytes = await module.arrayBuffer();
        return await WebAssembly.instantiate(bytes, imports);
    } else {
        const instance = await WebAssembly.instantiate(module, imports);

        if (instance instanceof WebAssembly.Instance) {
            return { instance, module };
        } else {
            return instance;
        }
    }

    function expectedResponseType(type) {
        switch (type) {
            case 'basic': case 'cors': case 'default': return true;
        }
        return false;
    }
}

function initSync(module) {
    if (wasm !== undefined) return wasm;


    if (module !== undefined) {
        if (Object.getPrototypeOf(module) === Object.prototype) {
            ({module} = module)
        } else {
            console.warn('using deprecated parameters for `initSync()`; pass a single object instead')
        }
    }

    const imports = __wbg_get_imports();
    if (!(module instanceof WebAssembly.Module)) {
        module = new WebAssembly.Module(module);
    }
    const instance = new WebAssembly.Instance(module, imports);
    return __wbg_finalize_init(instance, module);
}

let __wbg_init_promise;
async function __wbg_init(module_or_path) {
    if (wasm !== undefined) return wasm;
    if (__wbg_init_promise === undefined) {
        __wbg_init_promise = __wbg_init_once(module_or_path);
        __wbg_init_promise.catch(() => { __wbg_init_promise = undefined; });
    }
    return __wbg_init_promise;
}

async function __wbg_init_once(module_or_path) {

    if (module_or_path !== undefined) {
        if (Object.getPrototypeOf(module_or_path) === Object.prototype) {
            ({module_or_path} = module_or_path)
        } else {
            console.warn('using deprecated parameters for the initialization function; pass a single object instead')
        }
    }

    if (module_or_path === undefined) {
        module_or_path = new URL('media_bg.wasm', import.meta.url);
    }
    const imports = __wbg_get_imports();

    if (typeof module_or_path === 'string' || (typeof Request === 'function' && module_or_path instanceof Request) || (typeof URL === 'function' && module_or_path instanceof URL)) {
        module_or_path = fetch(module_or_path);
    }

    const { instance, module } = await __wbg_load(await module_or_path, imports);

    return __wbg_finalize_init(instance, module);
}

export { initSync, __wbg_init as default };
