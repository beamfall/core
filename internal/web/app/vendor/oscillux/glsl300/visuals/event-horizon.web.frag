#version 300 es
precision highp float;
precision highp int;
precision highp sampler2D;
uniform sampler2D uImage;
uniform sampler2D uPrev;
#define IMG(x) texture(uImage,(x))
#define IMGSIZE vec2(textureSize(uImage,0))
#define PREV(x) texture(uPrev,(x))
// SPDX-License-Identifier: AGPL-3.0-only
// Shared visual library: the prelude for the reference visual set
// (docs/shader-toolchain.md). Compiles as GLSL ES 3.00 and GLSL 450.
//
// Portable-subset rules for visual bodies:
//   - texture reads only through the IMG(uv) / PREV(uv) macros the wrapper defines
//   - two-argument arctangent is atan2_(y, x), never atan(y, x)
//   - no raw texture() calls and no derivatives beyond fwidth()
//   - visuals output linear HDR and never tonemap

const int NBANDS = 64;

struct VisualUniforms {
    vec2  resolution;
    float time;
    float dt;

    float amplitude;
    float bass;
    float mid;
    float treble;
    float beat;
    float beatPhase;
    float onset;

    float sensitivity;
    float param0;
    float param1;
    float param2;

    float level;
    float bassImpact;
    float spectralCentroid;
    float flux;
    float beatCount;
    float trailDecay;
    float barPhase;
    float downbeat;

    vec4 accent;
    vec4 motion;
    vec4 palette;
    vec4 presentation0;
    vec4 presentation1;
    vec4 safeRect;
    vec4 spectrum[16];
};

float atan2_(float y, float x) { return (x == 0.0 && y == 0.0) ? 0.0 : atan(y, x); }
float sq(float x) { return x * x; }
float safePow(float x, float y) { return x > 0.0 ? pow(x, y) : 0.0; }
vec3 safeNorm(vec3 v) { float d = dot(v, v); return d > 1e-12 ? v * inversesqrt(d) : vec3(0.0, 0.0, 1.0); }
float saturate(float x) { return clamp(x, 0.0, 1.0); }
vec3 saturate3(vec3 x) { return clamp(x, vec3(0.0), vec3(1.0)); }

// ---- spectrum reads ----
float band(VisualUniforms u, int i) {
    i = clamp(i, 0, NBANDS - 1);
    // Constant-index select: ANGLE lowers a dynamic index into a uniform array to a
    // per-call copy of the whole array, which cost 8x the frame time across the catalog.
    int k = i >> 2;
    vec4 q = k == 0 ? u.spectrum[0] : k == 1 ? u.spectrum[1] : k == 2 ? u.spectrum[2] : k == 3 ? u.spectrum[3] : k == 4 ? u.spectrum[4] : k == 5 ? u.spectrum[5] : k == 6 ? u.spectrum[6] : k == 7 ? u.spectrum[7] : k == 8 ? u.spectrum[8] : k == 9 ? u.spectrum[9] : k == 10 ? u.spectrum[10] : k == 11 ? u.spectrum[11] : k == 12 ? u.spectrum[12] : k == 13 ? u.spectrum[13] : k == 14 ? u.spectrum[14] : u.spectrum[15];
    return q[i & 3];
}

// Cover-fit a photo: screen uv -> image uv that fills the frame without stretching,
// cropping the overflow about the center. res and img are in pixels (IMGSIZE).
vec2 photoCover(vec2 uv, vec2 res, vec2 img) {
    vec2 s = res / max(img, vec2(1.0));
    return (uv - 0.5) * (s / max(s.x, s.y)) + 0.5;
}

float bandRange(VisualUniforms u, int lo, int hi) {
    lo = clamp(lo, 0, NBANDS); hi = clamp(hi, 0, NBANDS);
    float s = 0.0; int n = 0;
    for (int i = lo; i < hi; ++i) { s += band(u, i); n++; }
    return n > 0 ? s / float(n) : 0.0;
}

float bandAt(VisualUniforms u, float f) {
    float x = clamp(f, 0.0, 1.0) * float(NBANDS - 1);
    int i = int(x); float fr = x - float(i);
    return mix(band(u, i), band(u, i + 1), fr);
}

float bandAtWrapped(VisualUniforms u, float f) {
    float x = fract(f) * float(NBANDS);
    int i0 = int(floor(x)) % NBANDS;
    int i1 = (i0 + 1) % NBANDS;
    return mix(band(u, i0), band(u, i1), fract(x));
}

// ---- color: IQ cosine palettes ----
vec3 cosinePalette(float t, vec3 a, vec3 b, vec3 c, vec3 d) {
    return a + b * cos(6.2831853 * (c * t + d));
}

vec3 palNeon(float t) {
    return cosinePalette(t, vec3(0.50, 0.50, 0.50), vec3(0.50, 0.48, 0.44),
                            vec3(1.00, 1.00, 1.00), vec3(0.00, 0.18, 0.38));
}
vec3 palHeatIce(float t) {
    return cosinePalette(t, vec3(0.46, 0.36, 0.46), vec3(0.54, 0.48, 0.54),
                            vec3(1.00, 0.92, 1.18), vec3(0.02, 0.30, 0.58));
}
vec3 palNight(float t) {
    return cosinePalette(t, vec3(0.28, 0.34, 0.40), vec3(0.32, 0.40, 0.46),
                            vec3(1.10, 0.95, 1.25), vec3(0.55, 0.28, 0.05));
}

vec3 palCity(float t) {
    t = fract(t);
    vec3 hot = vec3(1.00, 0.18, 0.02);
    vec3 amber = vec3(1.00, 0.62, 0.05);
    vec3 mag = vec3(1.00, 0.04, 0.74);
    vec3 violet = vec3(0.42, 0.14, 1.00);
    vec3 cyan = vec3(0.00, 0.78, 1.00);
    vec3 blue = vec3(0.04, 0.22, 1.00);
    vec3 a = mix(hot, amber, smoothstep(0.00, 0.16, t));
    vec3 b = mix(a, mag, smoothstep(0.14, 0.42, t));
    vec3 c = mix(b, violet, smoothstep(0.38, 0.62, t));
    vec3 d = mix(c, cyan, smoothstep(0.58, 0.84, t));
    return mix(d, blue, smoothstep(0.82, 1.00, t));
}

// Signature palettes 1-4 and 8-31 share one shape: five stops blended across
// four smoothstep windows. Their data lives in one table, so palByIndex is a
// lookup instead of a 32-way branch inlined at every palette read. Rows 0 and
// 5-7 (palCity's six stops, the cosine palettes) are unused.
const vec3 PAL_STOPS[160] = vec3[160](
    vec3(0.0), vec3(0.0), vec3(0.0), vec3(0.0), vec3(0.0), // 0 city (palCity)
    vec3(1.00, 0.16, 0.01), vec3(1.00, 0.74, 0.08), vec3(1.00, 0.06, 0.42), vec3(0.06, 0.86, 1.00), vec3(0.06, 0.10, 0.38), // 1 emberIce
    vec3(0.36, 0.08, 1.00), vec3(1.00, 0.02, 0.86), vec3(0.02, 0.20, 1.00), vec3(0.00, 0.78, 1.00), vec3(1.00, 0.08, 0.12), // 2 ultraviolet
    vec3(0.02, 0.16, 1.00), vec3(0.00, 0.78, 1.00), vec3(0.94, 0.04, 0.92), vec3(0.42, 0.08, 1.00), vec3(1.00, 0.48, 0.04), // 3 deepSea
    vec3(1.00, 0.07, 0.02), vec3(1.00, 0.38, 0.02), vec3(1.00, 0.86, 0.08), vec3(1.00, 0.04, 0.62), vec3(0.00, 0.70, 1.00), // 4 solarFlare
    vec3(0.0), vec3(0.0), vec3(0.0), vec3(0.0), vec3(0.0), // 5 neon (cosine)
    vec3(0.0), vec3(0.0), vec3(0.0), vec3(0.0), vec3(0.0), // 6 heatIce (cosine)
    vec3(0.0), vec3(0.0), vec3(0.0), vec3(0.0), vec3(0.0), // 7 night (cosine)
    vec3(0.28, 0.04, 0.55), vec3(1.00, 0.05, 0.55), vec3(1.00, 0.35, 0.28), vec3(1.00, 0.78, 0.10), vec3(0.02, 0.72, 0.80), // 8 miami
    vec3(0.01, 0.02, 0.08), vec3(0.02, 0.08, 0.35), vec3(0.05, 0.25, 0.85), vec3(0.15, 0.55, 1.00), vec3(0.70, 0.90, 1.05), // 9 abyss
    vec3(0.30, 0.06, 0.28), vec3(0.85, 0.20, 0.45), vec3(1.00, 0.45, 0.60), vec3(1.00, 0.78, 0.82), vec3(1.00, 0.40, 0.32), // 10 sakura
    vec3(0.02, 0.35, 0.42), vec3(0.10, 0.75, 0.75), vec3(1.00, 0.90, 0.70), vec3(1.00, 0.55, 0.12), vec3(0.75, 0.20, 0.04), // 11 horizon
    vec3(0.30, 0.02, 0.04), vec3(0.85, 0.10, 0.05), vec3(1.00, 0.42, 0.03), vec3(1.00, 0.80, 0.10), vec3(1.00, 0.95, 0.55), // 12 moltenGold
    vec3(0.03, 0.07, 0.25), vec3(0.15, 0.40, 0.75), vec3(0.25, 0.80, 1.00), vec3(0.80, 0.95, 1.05), vec3(0.55, 0.55, 0.95), // 13 glacier
    vec3(0.06, 0.02, 0.06), vec3(0.35, 0.03, 0.12), vec3(0.65, 0.08, 0.22), vec3(0.85, 0.35, 0.45), vec3(0.55, 0.30, 0.50), // 14 velvet
    vec3(0.45, 0.22, 0.10), vec3(0.80, 0.40, 0.15), vec3(0.15, 0.60, 0.52), vec3(0.55, 0.85, 0.75), vec3(0.95, 0.92, 0.80), // 15 patina
    vec3(0.01, 0.10, 0.07), vec3(0.02, 0.38, 0.28), vec3(0.05, 0.62, 0.45), vec3(0.35, 0.85, 0.65), vec3(0.80, 1.00, 0.88), // 16 jade
    vec3(0.15, 0.06, 0.01), vec3(0.55, 0.25, 0.02), vec3(0.95, 0.55, 0.05), vec3(1.00, 0.80, 0.20), vec3(1.00, 0.95, 0.65), // 17 amber
    vec3(0.04, 0.04, 0.05), vec3(0.22, 0.24, 0.28), vec3(0.55, 0.58, 0.64), vec3(0.82, 0.86, 0.92), vec3(0.60, 0.66, 0.78), // 18 smoke
    vec3(1.00, 0.35, 0.70), vec3(0.75, 0.50, 0.95), vec3(0.35, 0.75, 1.00), vec3(0.45, 0.95, 0.80), vec3(1.00, 0.90, 0.45), // 19 candy
    vec3(0.12, 0.01, 0.03), vec3(0.60, 0.02, 0.06), vec3(1.00, 0.10, 0.05), vec3(1.00, 0.50, 0.05), vec3(1.60, 1.30, 1.00), // 20 infrared
    vec3(0.02, 0.20, 0.28), vec3(0.02, 0.55, 0.60), vec3(0.10, 0.85, 0.85), vec3(0.55, 0.95, 0.85), vec3(0.95, 0.80, 0.50), // 21 lagoon
    vec3(0.55, 0.35, 0.18), vec3(0.85, 0.45, 0.25), vec3(0.95, 0.65, 0.45), vec3(0.75, 0.70, 0.45), vec3(1.00, 0.90, 0.70), // 22 desert
    vec3(0.25, 0.05, 0.60), vec3(0.08, 0.30, 0.95), vec3(0.00, 0.80, 0.80), vec3(0.82, 0.95, 0.12), vec3(0.45, 0.08, 0.75), // 23 absinthe
    vec3(0.28, 0.08, 0.20), vec3(0.85, 0.22, 0.38), vec3(1.00, 0.45, 0.38), vec3(1.00, 0.78, 0.58), vec3(0.92, 0.62, 0.28), // 24 roseGold
    vec3(0.05, 0.02, 0.15), vec3(0.15, 0.08, 0.50), vec3(0.85, 0.25, 0.75), vec3(0.30, 0.55, 1.00), vec3(1.20, 1.15, 1.30), // 25 deepSpace
    vec3(0.50, 0.50, 0.12), vec3(0.75, 0.70, 0.15), vec3(0.45, 0.08, 0.20), vec3(0.70, 0.20, 0.40), vec3(0.80, 0.65, 0.25), // 26 tuscany
    vec3(0.03, 0.02, 0.06), vec3(0.12, 0.05, 0.25), vec3(1.00, 0.05, 0.60), vec3(0.10, 0.08, 0.30), vec3(0.05, 0.04, 0.10), // 27 neonNoir
    vec3(0.75, 0.82, 0.92), vec3(0.95, 0.97, 1.00), vec3(1.00, 0.92, 0.90), vec3(0.98, 1.00, 0.98), vec3(0.70, 0.75, 0.88), // 28 porcelain
    vec3(0.08, 0.04, 0.03), vec3(0.38, 0.12, 0.06), vec3(0.72, 0.28, 0.08), vec3(0.90, 0.55, 0.15), vec3(0.30, 0.15, 0.10), // 29 rust
    vec3(0.20, 0.04, 0.05), vec3(0.65, 0.05, 0.15), vec3(1.00, 0.15, 0.10), vec3(1.00, 0.85, 0.65), vec3(0.80, 0.45, 0.15), // 30 cherryCola
    vec3(1.00, 0.06, 0.10), vec3(1.00, 0.75, 0.05), vec3(0.00, 0.85, 0.75), vec3(0.10, 0.30, 1.00), vec3(0.75, 0.10, 0.95) // 31 prismatic
);
const vec2 PAL_EDGES[128] = vec2[128](
    vec2(0.0), vec2(0.0), vec2(0.0), vec2(0.0), // 0
    vec2(0.00, 0.24), vec2(0.20, 0.50), vec2(0.46, 0.78), vec2(0.76, 1.00), // 1
    vec2(0.00, 0.28), vec2(0.24, 0.56), vec2(0.52, 0.80), vec2(0.78, 1.00), // 2
    vec2(0.00, 0.28), vec2(0.24, 0.54), vec2(0.50, 0.76), vec2(0.74, 1.00), // 3
    vec2(0.00, 0.24), vec2(0.20, 0.44), vec2(0.40, 0.72), vec2(0.70, 1.00), // 4
    vec2(0.0), vec2(0.0), vec2(0.0), vec2(0.0), // 5
    vec2(0.0), vec2(0.0), vec2(0.0), vec2(0.0), // 6
    vec2(0.0), vec2(0.0), vec2(0.0), vec2(0.0), // 7
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 8
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 9
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 10
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 11
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 12
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 13
    vec2(0.00, 0.45), vec2(0.42, 0.68), vec2(0.64, 0.86), vec2(0.84, 1.00), // 14
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 15
    vec2(0.00, 0.40), vec2(0.36, 0.64), vec2(0.60, 0.84), vec2(0.82, 1.00), // 16
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 17
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 18
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 19
    vec2(0.00, 0.30), vec2(0.26, 0.55), vec2(0.50, 0.80), vec2(0.84, 1.00), // 20
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 21
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 22
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 23
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 24
    vec2(0.00, 0.35), vec2(0.32, 0.62), vec2(0.58, 0.80), vec2(0.82, 0.90), // 25
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 26
    vec2(0.28, 0.46), vec2(0.44, 0.52), vec2(0.50, 0.60), vec2(0.58, 0.95), // 27
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 28
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 29
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00), // 30
    vec2(0.00, 0.26), vec2(0.24, 0.52), vec2(0.48, 0.78), vec2(0.76, 1.00) // 31
);

vec3 palStops(float t, int idx) {
    t = fract(t);
    vec3 c = PAL_STOPS[idx * 5];
    for (int s = 1; s < 5; ++s) {
        vec2 e = PAL_EDGES[idx * 4 + s - 1];
        c = mix(c, PAL_STOPS[idx * 5 + s], smoothstep(e.x, e.y, t));
    }
    return c;
}

vec3 palEmberIce(float t) { return palStops(t, 1); }

vec3 palUltraviolet(float t) { return palStops(t, 2); }

vec3 palDeepSea(float t) { return palStops(t, 3); }

vec3 palSolarFlare(float t) { return palStops(t, 4); }

// Miami sunset: deep purple -> hot pink -> coral -> gold -> teal.
vec3 palMiami(float t) { return palStops(t, 8); }

// Abyss: monochrome blue depth — near-black -> navy -> cobalt -> azure -> pale cyan.
vec3 palAbyss(float t) { return palStops(t, 9); }

// Sakura: muted rose — deep plum -> rose -> blush -> petal white -> soft coral.
vec3 palSakura(float t) { return palStops(t, 10); }

// Horizon: film teal/orange duotone — deep teal -> cyan -> cream -> amber -> burnt orange.
vec3 palHorizon(float t) { return palStops(t, 11); }

// Molten gold: warm-only — maroon -> crimson -> orange -> gold -> pale gold.
vec3 palMoltenGold(float t) { return palStops(t, 12); }

// Glacier: cold pale — midnight navy -> steel blue -> ice cyan -> white-blue -> pale violet.
vec3 palGlacier(float t) { return palStops(t, 13); }

// Velvet: dark wine, dwells long in shadow before dusty rose -> mauve.
vec3 palVelvet(float t) { return palStops(t, 14); }

// Patina: earthy — copper -> rust -> verdigris teal -> seafoam -> bone.
vec3 palPatina(float t) { return palStops(t, 15); }

// Jade: deep pine -> jade -> seafoam -> pale mint; dwells dark.
vec3 palJade(float t) { return palStops(t, 16); }

// Amber: committed honey monochrome — umber -> amber -> honey gold -> pale straw.
vec3 palAmber(float t) { return palStops(t, 17); }

// Smoke: near-grayscale — charcoal -> slate -> silver -> white smoke -> blue-grey.
vec3 palSmoke(float t) { return palStops(t, 18); }

// Candy: bright pastel — bubblegum pink -> lilac -> sky cyan -> mint -> lemon.
vec3 palCandy(float t) { return palStops(t, 19); }

// Infrared: heat ramp, white-hot held to the very top.
vec3 palInfrared(float t) { return palStops(t, 20); }

// Lagoon: deep sea green -> turquoise -> aqua -> seafoam -> warm sand.
vec3 palLagoon(float t) { return palStops(t, 21); }

// Desert: muted earth — sand -> terracotta -> dusty rose -> sage -> cream.
vec3 palDesert(float t) { return palStops(t, 22); }

// Absinthe: violet -> electric blue -> cyan -> golden lime -> violet.
vec3 palAbsinthe(float t) { return palStops(t, 23); }

// Rose gold: muted metallic — deep mauve -> rose -> salmon -> champagne -> antique gold.
vec3 palRoseGold(float t) { return palStops(t, 24); }

// Deep space: dark-dominant nebula; narrow starlight-white burst near the top.
vec3 palDeepSpace(float t) { return palStops(t, 25); }

// Tuscany: olive & wine — olive gold -> chartreuse-olive -> deep wine -> plum -> brass.
vec3 palTuscany(float t) { return palStops(t, 26); }

// Neon noir: black with a single narrow hot-magenta spike.
vec3 palNeonNoir(float t) { return palStops(t, 27); }

// Porcelain: white-dominant — pale blue shadow -> white -> blush hint -> white -> grey-blue.
vec3 palPorcelain(float t) { return palStops(t, 28); }

// Rust: iron oxide — near-black -> oxide brown -> rust orange -> ochre -> dark umber.
vec3 palRust(float t) { return palStops(t, 29); }

// Cherry cola: dark cherry -> crimson -> red-orange -> cream -> caramel.
vec3 palCherryCola(float t) { return palStops(t, 30); }

// Prismatic: full rainbow sweep, high saturation.
vec3 palPrismatic(float t) { return palStops(t, 31); }

vec3 palByIndex(float t, int idx) {
    idx = clamp(idx, 0, 31);
    if (idx == 0) return palCity(t);
    if (idx == 5) return palNeon(t);
    if (idx == 6) return palHeatIce(t);
    if (idx == 7) return palNight(t);
    return palStops(t, idx);
}

vec3 sanitizeColor(vec3 col) {
    // NaN/Inf guard (isfinite/select port): NaN*0 and Inf*0 are NaN, so col*0 != 0 catches both.
    bvec3 bad = notEqual(col * 0.0, vec3(0.0));
    col = mix(col, vec3(0.0), bad);
    return clamp(col, vec3(0.0), vec3(16.0));
}

vec3 suppressGreenCast(vec3 col) {
    col = sanitizeColor(col);
    float rb = max(col.r, col.b);
    float lum = (col.r + col.g + col.b) * 0.3333333;
    float greenCap = max(rb * 1.08, lum * 0.78);
    float excess = max(0.0, col.g - greenCap);
    col.g -= excess * 0.78;
    col.b += excess * 0.86;
    col.r += excess * 0.34;
    return col;
}

// beatArc rises from 0 at the beat to 1 mid-beat and back to 0 by the next beat, so a hue
// shift driven by it has no step at the beat wrap (a raw beatPhase term jumps by its full
// amount on every beat, which reads as a flash over the whole frame; CORE-2659).
float beatArc(VisualUniforms u) {
    return 0.5 - 0.5 * cos(6.2831853 * u.beatPhase);
}

// Green-cast suppression is applied ONCE to the finished frame by the platform
// wrapper, not per palette read. Per-sample suppression was both expensive
// (~15 extra ops on every one of up to 120 palette reads per pixel, since most
// visuals call palVisual inside a loop) and wrong under accumulation:
// suppress(a) + suppress(b) != suppress(a + b) for a non-linear correction.
vec3 palVisual(float t, VisualUniforms u) {
    if (u.palette.x >= 0.0) {
        return palByIndex(t, int(floor(u.palette.x + 0.5)));
    }
    float phase = u.palette.z;
    // mod() not % : GLSL leaves integer % undefined when either operand is
    // negative, and a host may hand us a negative free-mode phase.
    int a = int(mod(floor(phase), 32.0));
    int b = int(mod(float(a + 1), 32.0));
    float blend = smoothstep(0.18, 0.82, fract(phase));
    float nudge = beatArc(u) * 0.015 + u.spectralCentroid * 0.08;
    return mix(palByIndex(t + nudge, a), palByIndex(t + nudge, b), blend);
}

float luma(vec3 c) { return dot(c, vec3(0.2126, 0.7152, 0.0722)); } // Rec.709

// The colour c at Rec.709 linear luminance y, its hue kept (CORE-3280): negative channels
// (a palette can swing one below zero, which the display would clip and brighten) are dropped,
// then c is scaled to y or, where c at full strength is darker than y, mixed with white up to y.
// Past white (y > 1, an HDR target) the white is scaled to y: no hue is left to keep there, and
// the mix never runs past white, which would push the other channels over the dominant one.
// Beat and motion accents on a large area recolour at a fixed luminance this way, so they read
// as a hue change and not a flash the limiter has to hold (docs/shader-toolchain.md).
vec3 atLuma(vec3 c, float y) {
    c = max(c, vec3(0.0));
    vec3 c1 = c / max(max(c.r, c.g), max(c.b, 1e-4));
    float l1 = luma(c1);
    if (l1 >= y) return c1 * (y / max(l1, 1e-4));
    return mix(c1, vec3(1.0), saturate((y - l1) / max(1.0 - l1, 1e-4))) * max(y, 1.0);
}

// Onset whitening toward warm white at col's own luminance (CORE-3280): until v0.2.25 it mixed
// toward HDR warm white vec3(2.6, 2.35, 2.10), so every onset was a luminance flash.
vec3 peakWhite(vec3 col, float peak) {
    // vec3(2.6, 2.35, 2.10) scaled to unit Rec.709 luminance
    const vec3 WARM_WHITE = vec3(1.0901, 0.98528, 0.88047);
    return mix(col, WARM_WHITE * luma(col), saturate(peak));
}

vec3 palRoleTrace(float t, VisualUniforms u) {
    return palVisual(t + 0.03 * beatArc(u), u);
}

vec3 palRoleBass(float t, VisualUniforms u) {
    vec3 hot = palVisual(0.03 + t * 0.18 + 0.04 * beatArc(u), u);
    vec3 body = palVisual(t + 0.10, u);
    return mix(body, hot, 0.62 + 0.25 * u.bassImpact);
}

vec3 palRoleTreble(float t, VisualUniforms u) {
    vec3 spark = palVisual(0.62 + t * 0.28 + 0.10 * u.spectralCentroid, u);
    return peakWhite(spark, u.treble * u.onset * 0.14);
}

vec3 palRolePeak(float t, VisualUniforms u) {
    return peakWhite(palVisual(t + 0.08 * u.spectralCentroid, u), saturate(u.onset * 0.18 + u.bassImpact * 0.10));
}

vec3 palRoleFog(float t, VisualUniforms u) {
    vec3 c = palVisual(t + 0.04 * u.spectralCentroid, u);
    float grey = luma(c);
    return mix(vec3(grey * 0.62), c, 0.42);
}

vec3 palRoleRim(float t, VisualUniforms u) {
    return mix(palVisual(t, u), palRolePeak(t + 0.18, u), 0.35 + 0.35 * u.flux);
}

vec3 accentize(vec3 col, vec4 accent, float amt) {
    vec3 a = normalize(accent.rgb + 1e-3);
    return mix(col, col * (0.5 + a), clamp(amt, 0.0, 1.0));
}

float beatRadians(VisualUniforms u, float offset) {
    return (u.beatPhase + offset) * 6.2831853;
}

float beatWave(VisualUniforms u, float offset) {
    return 0.5 + 0.5 * sin(beatRadians(u, offset));
}

float phasePulse(VisualUniforms u, float offset, float width) {
    float d = abs(fract(u.beatPhase - offset + 0.5) - 0.5);
    return exp(-d * d / max(width * width, 1e-4));
}

// ---- frame fit ----
// Column layouts are authored for a 16:9 frame. columnFit is the share of the authored columns
// that fits this frame at their authored width measured against the frame's height: 1 at 16:9 or
// wider, about 0.26 on a portrait phone. fitColumns turns it into a count, at least `minimum` and
// never more than one column per 4 px. A visual draws its x widths divided by
// fitColumns / authored, so a narrow frame gets fewer, wider columns instead of the same count
// squeezed together.
float columnFit(VisualUniforms u) {
    return clamp(u.resolution.x / max(u.resolution.y, 1.0) * (9.0 / 16.0), 0.0, 1.0);
}
int fitColumns(VisualUniforms u, int authored, int minimum) {
    float n = min(float(authored) * columnFit(u), u.resolution.x / 4.0);
    return clamp(int(floor(n + 0.5)), min(minimum, authored), authored);
}

// ---- presentation hooks ----
float presentationMode(VisualUniforms u) { return u.presentation0.x; }
float presentationChrome(VisualUniforms u) { return u.presentation0.y; }
float presentationMetadata(VisualUniforms u) { return u.presentation0.z; }
float presentationIntensity(VisualUniforms u) { return clamp(u.presentation1.x, 0.0, 1.0); }

float safeRectMask(vec2 uv, vec4 rect, float feather) {
    vec2 lo = smoothstep(rect.xy - feather, rect.xy + feather, uv);
    vec2 hi = smoothstep(1.0 - rect.zw - feather, 1.0 - rect.zw + feather, 1.0 - uv);
    return lo.x * lo.y * hi.x * hi.y;
}

float overlaySafeMask(vec2 uv, VisualUniforms u) {
    return safeRectMask(uv, u.safeRect, 0.025);
}

// ---- geometry / line helpers ----
mat2 rot2(float a) {
    float c = cos(a), s = sin(a);
    return mat2(c, -s, s, c);
}

// Centered coordinates lean toward the frame's short side: y spans -1..1 on a
// landscape frame; on a portrait one the scene zooms out by aspect^-0.7, so x spans
// about -0.8..0.8 on a phone held upright (-0.46..0.46 without it) and a subject
// authored within radius 1 keeps most of its width without shrinking to a dot.
// Unchanged at aspect >= 1.
float shortSideFit(float aspect) {
    return pow(clamp(aspect, 0.05, 1.0), -0.7);
}

vec2 centered(vec2 uv, vec2 res) {
    vec2 p = uv * 2.0 - 1.0;
    float aspect = res.x / max(res.y, 1.0);
    p.x *= aspect;
    return p * shortSideFit(aspect);
}

vec2 motionCentered(vec2 uv, VisualUniforms u) {
    vec2 p = uv * 2.0 - 1.0;
    float aspect = u.resolution.x / max(u.resolution.y, 1.0);
    p.x *= aspect;

    float angle = u.motion.x;
    if (abs(angle) > 0.0001) {
        p = rot2(angle) * p;
    }

    float tx = u.motion.y;
    float ty = u.motion.z;
    float depth = u.motion.w;
    if (abs(tx) + abs(ty) + abs(depth) > 0.0001) {
        float y = p.y;
        float x = p.x / max(aspect, 1e-3);
        float z = 1.0 + depth + x * tx + y * ty;
        z = max(0.35, z);
        p /= z;
        p.y += ty * 0.18;
        p.x += tx * aspect * 0.10;
    }

    return p * shortSideFit(aspect);
}

float aaFill(float d) {
    float w = max(fwidth(d), 1e-5);
    return clamp(0.5 - d / w, 0.0, 1.0);
}
float aaLine(float d, float halfWidth) {
    float w = max(fwidth(d), 1e-5);
    return 1.0 - smoothstep(halfWidth, halfWidth + w, abs(d));
}
// Repeating line at fract(phase) == 0.5. Takes the CONTINUOUS phase so fwidth
// never sees the fract() 1->0 jump: aaLine(fract(p)-0.5, hw) reads fwidth ~= 1.0
// on the quad straddling the wrap and returns ~0.5 there, painting a ghost line
// at every cell boundary. Always use this for cyclic/repeating rulings.
float aaLineCyclic(float phase, float halfWidth) {
    float w = max(fwidth(phase), 1e-5);
    return 1.0 - smoothstep(halfWidth, halfWidth + w, abs(fract(phase) - 0.5));
}

// ---- noise toolbox ----
// Hashes are integer work, written for Oscillux: each float input's bit pattern
// is chained through an xorshift-multiply mixer (multipliers and seeds chosen
// for this library by an avalanche search), and the top 24 bits become a float
// in [0, 1). Every distinct input gives its own value, and the same value on
// every GPU and backend: no sin(), no reliance on float rounding.
uint hashBits(float x) {
    uint b = floatBitsToUint(x);
    return b == 0x80000000u ? 0u : b; // -0.0 hashes as 0.0
}
uint hashMix(uint h) {
    h ^= h >> 16u;
    h *= 0xa7d471dbu;
    h ^= h >> 14u;
    h *= 0x76a997d3u;
    h ^= h >> 16u;
    return h;
}
float hashUnit(uint h) { return float(h >> 8u) * (1.0 / 16777216.0); }
uint hashKey(vec2 p) { return hashMix(hashMix(hashBits(p.x) ^ 0xed81fd3au) ^ hashBits(p.y)); }
uint hashKey(vec3 p) { return hashMix(hashKey(p.xy) ^ hashBits(p.z)); }
float hash11(float p) { return hashUnit(hashMix(hashBits(p) ^ 0xed81fd3au)); }
float hash21(vec2 p) { return hashUnit(hashKey(p)); }
vec2 hash22(vec2 p) {
    uint h = hashKey(p);
    return vec2(hashUnit(h), hashUnit(hashMix(h ^ 0x6294a626u)));
}
float hash31(vec3 p) { return hashUnit(hashKey(p)); }
float vnoise(vec2 p) {
    vec2 i = floor(p), f = fract(p);
    vec2 w = f * f * (3.0 - 2.0 * f);
    float a = hash21(i + vec2(0, 0));
    float b = hash21(i + vec2(1, 0));
    float c = hash21(i + vec2(0, 1));
    float d = hash21(i + vec2(1, 1));
    return mix(mix(a, b, w.x), mix(c, d, w.x), w.y);
}
// Octave step: scale by 2 and rotate ~36.87 deg (3-4-5 triangle), so the
// value-noise lattice of successive octaves never lines up on the axes.
const mat2 FBM_OCTAVE = mat2(1.6, 1.2, -1.2, 1.6);
float fbm(vec2 p) {
    float v = 0.0, a = 0.5;
    for (int i = 0; i < 5; ++i) { v += a * vnoise(p); p = FBM_OCTAVE * p; a *= 0.5; }
    return v;
}
float fbmRidged(vec2 p) {
    float v = 0.0, a = 0.5;
    for (int i = 0; i < 5; ++i) {
        float n = 1.0 - abs(2.0 * vnoise(p) - 1.0);
        v += a * n * n; p = FBM_OCTAVE * p; a *= 0.5;
    }
    return v;
}

vec3 hsv2rgb(vec3 c) {
    vec3 p = abs(fract(c.xxx + vec3(1.0, 2.0/3.0, 1.0/3.0)) * 6.0 - 3.0);
    return c.z * mix(vec3(1.0), clamp(p - 1.0, 0.0, 1.0), c.y);
}

// POST CHAIN ONLY — visuals must not call this.
vec3 tonemap(vec3 x) {
    x = (x * (2.51 * x + 0.03)) / (x * (2.43 * x + 0.59) + 0.14);
    return pow(clamp(x, vec3(0.0), vec3(1.0)), vec3(1.0 / 2.2));
}

// SPDX-License-Identifier: AGPL-3.0-only
// Shared helpers for the Oscillux originals, joined after library.glsl: the
// beat-locked flight speed, the eased roll, the detail level the host can
// afford and a few common shapes. Every function is a pure function of its
// arguments, so all targets agree.

// Speed profile, in distance per beat, over a 32-beat cycle: cruise, build,
// burst, a hard brake, a slow breakdown drift, then a build to a final burst.
float osBeatSpeed(float n) {
    float k = mod(n, 32.0);
    if (k < 4.0) return 1.0;
    if (k < 8.0) return 1.0 + 0.3 * (k - 3.0);
    if (k < 12.0) return 3.5;
    if (k < 13.0) return 1.6;
    if (k < 14.0) return 0.45;
    if (k < 20.0) return 0.9 + 0.1 * (k - 14.0);
    if (k < 24.0) return 0.6;
    if (k < 28.0) return 1.5 + 0.75 * (k - 24.0);
    if (k < 31.0) return 4.5;
    return 2.4;
}

// Prefix distances for the 32 trapezoids between successive osBeatSpeed values,
// rounded in accumulation order. Do not integrate the entire cycle per pixel.
const float OS_FLIGHT_DIST[33] = float[33](
    0.0, 1.0, 2.0, 3.0,
    4.150000095367432, 5.600000381469727, 7.350000381469727, 9.40000057220459,
    12.25, 15.75, 19.25, 22.75,
    25.299999237060547, 26.32499885559082, 26.999998092651367, 27.94999885559082,
    28.999998092651367, 30.14999771118164, 31.39999771118164, 32.749996185302734,
    33.749996185302734, 34.34999465942383, 34.94999313354492, 35.549991607666016,
    36.59999084472656, 38.47499084472656, 41.09999084472656, 44.47499084472656,
    48.59999084472656, 53.09999084472656, 57.59999084472656, 61.049991607666016,
    62.74999237060547
);

// The flight state is a pure function of the uniforms, so every target and
// frame rate computes the same camera. Within a beat the speed ramps linearly
// from this beat's value to the next one's, so velocity never jumps and the
// distance is its exact integral. x = distance, y = speed in beats' units.
vec2 osFlight(VisualUniforms u, float cruise, float surge) {
    float n = floor(u.beatCount);
    float cycle = OS_FLIGHT_DIST[32];
    float before = OS_FLIGHT_DIST[int(mod(n, 32.0))];
    float ph = saturate(u.beatPhase);
    float v0 = osBeatSpeed(n);
    float v1 = osBeatSpeed(n + 1.0);
    float beats = floor(n / 32.0) * cycle + before + v0 * ph + 0.5 * (v1 - v0) * ph * ph;
    float v = mix(v0, v1, ph);
    // A fifth of the motion is steady; the rest follows the profile, so a burst
    // runs about four times cruise and a brake drops to about half.
    return vec2(u.time * cruise * 0.2 + beats * (cruise * 0.4 + surge), v);
}

// Detail the host can afford: 1, the default, down to 0. Hosts lower it with
// presentation1.y, a reduction in [0, 1], to hold their frame rate.
float osDetail(VisualUniforms u) { return 1.0 - saturate(u.presentation1.y); }

// Loudness gate for beat-driven flashes and pulses: silent or quiet calm music
// (level <= 0.16) stays calm and steady, while normal/loud playback (level >= 0.45,
// including beat-lint's 0.60 and loud's 0.85) responds in full.
float osBeatGate(VisualUniforms u) {
    return smoothstep(0.16, 0.45, saturate(u.level));
}

float osCalmBeat(VisualUniforms u) {
    return u.beat * osBeatGate(u);
}

// Bank angle: every eight beats the roll picks a new side (a golden-angle
// walk) and eases toward it across the whole span, so it never stops and starts.
float osBank(VisualUniforms u, float amount) {
    float b = (u.beatCount + saturate(u.beatPhase)) / 8.0;
    float k = floor(b);
    return amount * mix(sin(k * 2.39996), sin((k + 1.0) * 2.39996), smoothstep(0.0, 1.0, b - k));
}

// Ray direction for a camera at ro looking at ta, rolled by roll, with
// focal length fov (larger is narrower). p is the centred pixel position.
vec3 osCamera(vec3 ro, vec3 ta, float roll, float fov, vec2 p) {
    vec3 fw = normalize(ta - ro);
    vec3 up = vec3(sin(roll), cos(roll), 0.0);
    vec3 rt = normalize(cross(fw, up));
    vec3 cu = cross(rt, fw);
    return normalize(p.x * rt + p.y * cu + fov * fw);
}

float osBox(vec3 p, vec3 b) {
    vec3 q = abs(p) - b;
    return length(max(q, 0.0)) + min(max(q.x, max(q.y, q.z)), 0.0);
}

// Smooth union with blend radius k.
float osSmin(float a, float b, float k) {
    float h = saturate(0.5 + 0.5 * (b - a) / k);
    return mix(b, a, h) - k * h * (1.0 - h);
}

// Round a march step count from a detail-scaled float, so every target
// agrees on the count.
int osSteps(float lo, float hi, float detail) { return int(mix(lo, hi, detail) + 0.5); }

// ---- vivid palettes ----
// In the hosts' free palette mode (palette.x < 0) the originals read this set
// instead of the library's: sixteen loops of five saturated stops in linear
// light, each a few hue families with a contrasting accent. palette.z tours
// them, cross-fading from one to the next, and also walks t by a quarter loop
// per palette (four whole loops per tour, so the wrap is seamless), so a visual
// that reads only a narrow range of t still meets every stop. Manifest mode
// (palette.x >= 0) keeps the library palettes, so reference renders do not
// change.
const vec3 OS_PAL[80] = vec3[80](
    vec3(1.000, 0.033, 0.133), vec3(1.000, 0.262, 0.010), vec3(1.000, 0.807, 0.010), vec3(0.033, 1.000, 0.262), vec3(0.000, 0.578, 1.000), // 0 tropicPunch
    vec3(0.000, 0.784, 1.000), vec3(0.027, 0.105, 1.000), vec3(0.479, 0.022, 1.000), vec3(1.000, 0.027, 0.309), vec3(1.000, 0.323, 0.014), // 1 synthSunset
    vec3(0.000, 1.000, 0.578), vec3(0.000, 0.392, 1.000), vec3(1.000, 0.078, 0.366), vec3(1.000, 0.434, 0.000), vec3(1.000, 0.102, 0.037), // 2 lagoonPop
    vec3(0.565, 1.000, 0.000), vec3(1.000, 0.791, 0.000), vec3(1.000, 0.195, 0.000), vec3(1.000, 0.000, 0.100), vec3(0.000, 1.000, 0.195), // 3 acidCitrus
    vec3(0.000, 0.871, 1.000), vec3(0.000, 0.133, 1.000), vec3(1.000, 0.047, 0.000), vec3(1.000, 0.552, 0.000), vec3(1.000, 0.000, 0.156), // 4 iceFire
    vec3(0.000, 1.000, 0.332), vec3(0.000, 0.658, 1.000), vec3(0.047, 0.102, 0.991), vec3(1.000, 0.823, 0.000), vec3(0.328, 1.000, 0.000), // 5 electricMint
    vec3(1.000, 0.347, 0.000), vec3(1.000, 0.074, 0.000), vec3(0.791, 0.000, 0.195), vec3(0.144, 0.000, 0.905), vec3(0.000, 0.539, 1.000), // 6 mangoBerry
    vec3(1.000, 0.050, 0.371), vec3(1.000, 0.347, 0.050), vec3(1.000, 0.784, 0.050), vec3(0.050, 1.000, 0.434), vec3(0.050, 0.479, 1.000), // 7 candyShop
    vec3(0.000, 1.000, 0.235), vec3(0.000, 0.745, 0.565), vec3(0.000, 0.296, 1.000), vec3(0.254, 0.024, 1.000), vec3(1.000, 0.028, 0.631), // 8 aurora
    vec3(1.000, 0.014, 0.014), vec3(1.000, 0.144, 0.000), vec3(1.000, 0.479, 0.000), vec3(1.000, 0.791, 0.000), vec3(1.000, 0.000, 0.212), // 9 lavaLamp
    vec3(0.784, 1.000, 0.000), vec3(0.000, 1.000, 0.133), vec3(0.000, 0.694, 1.000), vec3(0.000, 0.080, 1.000), vec3(1.000, 0.434, 0.000), // 10 cyberLime
    vec3(1.000, 0.102, 0.114), vec3(1.000, 0.026, 0.301), vec3(0.397, 0.045, 1.000), vec3(0.026, 0.198, 1.000), vec3(0.000, 0.807, 0.565), // 11 coralReef
    vec3(1.000, 0.631, 0.000), vec3(1.000, 0.254, 0.000), vec3(1.000, 0.044, 0.044), vec3(1.000, 0.195, 0.000), vec3(1.000, 0.871, 0.074), // 12 goldRush
    vec3(0.000, 0.010, 1.000), vec3(0.000, 0.283, 1.000), vec3(0.000, 0.913, 0.658), vec3(0.328, 1.000, 0.000), vec3(1.000, 0.791, 0.000), // 13 deepNeon
    vec3(1.000, 0.195, 0.565), vec3(0.571, 0.205, 1.000), vec3(0.195, 0.392, 1.000), vec3(0.195, 1.000, 0.745), vec3(1.000, 0.871, 0.195), // 14 bubbleTea
    vec3(1.000, 0.000, 0.091), vec3(0.133, 0.000, 1.000), vec3(0.000, 0.451, 1.000), vec3(0.000, 1.000, 0.665), vec3(0.468, 1.000, 0.000) // 15 neonTokyo
);
const float OS_PAL_COUNT = 16.0;

// Linear mix that keeps the endpoints' channel range, so a blend between two
// saturated colours stays saturated instead of passing through grey.
vec3 osVividMix(vec3 a, vec3 b, float w) {
    vec3 m = mix(a, b, w);
    float lo = min(m.r, min(m.g, m.b)), hi = max(m.r, max(m.g, m.b));
    float tlo = mix(min(a.r, min(a.g, a.b)), min(b.r, min(b.g, b.b)), w);
    float thi = mix(max(a.r, max(a.g, a.b)), max(b.r, max(b.g, b.b)), w);
    return tlo + (m - lo) * ((thi - tlo) / max(hi - lo, 1e-3));
}

vec3 osPalLoop(float t, int idx) {
    float f = fract(t) * 5.0;
    int i = int(floor(f));
    i = clamp(i, 0, 4);
    int j = i == 4 ? 0 : i + 1;
    return osVividMix(OS_PAL[idx * 5 + i], OS_PAL[idx * 5 + j], smoothstep(0.0, 1.0, f - float(i)));
}

vec3 osPalVisual(float t, VisualUniforms u) {
    if (u.palette.x >= 0.0) return palVisual(t, u);
    float phase = u.palette.z;
    int a = int(mod(floor(phase), OS_PAL_COUNT));
    int b = int(mod(float(a + 1), OS_PAL_COUNT));
    float blend = smoothstep(0.18, 0.82, fract(phase));
    float nudge = phase * 0.25 + beatArc(u) * 0.015 + u.spectralCentroid * 0.08;
    return osVividMix(osPalLoop(t + nudge, a), osPalLoop(t + nudge, b), blend);
}

// The calm visuals' audio response, 0..0.25: the music's level, which rises
// and falls with the song, scaled by the sensitivity. Not the kick: a calm
// visual's light never jumps on the beat.
float osCalmBreath(VisualUniforms u) {
    return 0.25 * saturate(u.level) * (0.5 + 0.5 * u.sensitivity);
}

// The calm visuals' palette read: the visual's own library palette `own`
// (its manifest palette) at t, with no beat or spectral nudge. Under the vivid
// palette tour (palette.x < 0) a calm visual keeps `own`: the tour moves
// through sixteen neon palettes of very different brightness every few
// seconds, which turns a moonlit sea orange and swells the light, so vivid
// leaves a calm visual only its present-pass saturation. A host's manifest
// palette (palette.x >= 0) still replaces it.
vec3 osPalCalm(float t, int own, VisualUniforms u) {
    return palByIndex(t, u.palette.x >= 0.0 ? int(floor(u.palette.x + 0.5)) : own);
}

// Keep the authored light level when the host requests the vivid tour.
// Only the tour changes hue here. Music already drives the scene geometry
// and local accents, so it need not shift every colour stop as well.
vec3 osPalTour(float t, int own, VisualUniforms u) {
    vec3 base = osPalCalm(t, own, u);
    if (u.palette.x >= 0.0) return base;
    float steady = t - beatArc(u) * 0.015 - u.spectralCentroid * 0.08;
    return atLuma(osPalVisual(steady, u), luma(base));
}

// The library's palette roles, reading osPalVisual.
vec3 osPalRoleTrace(float t, VisualUniforms u) { return osPalVisual(t + 0.03 * beatArc(u), u); }
vec3 osPalRoleBass(float t, VisualUniforms u) {
    vec3 hot = osPalVisual(0.03 + t * 0.18 + 0.04 * beatArc(u), u);
    vec3 body = osPalVisual(t + 0.10, u);
    return mix(body, hot, 0.62 + 0.25 * u.bassImpact);
}
vec3 osPalRoleTreble(float t, VisualUniforms u) {
    vec3 spark = osPalVisual(0.62 + t * 0.28 + 0.10 * u.spectralCentroid, u);
    return peakWhite(spark, u.treble * u.onset * 0.14);
}
vec3 osPalRolePeak(float t, VisualUniforms u) {
    return peakWhite(osPalVisual(t + 0.08 * u.spectralCentroid, u), saturate(u.onset * 0.18 + u.bassImpact * 0.10));
}
vec3 osPalRoleFog(float t, VisualUniforms u) {
    vec3 c = osPalVisual(t + 0.04 * u.spectralCentroid, u);
    return mix(vec3(luma(c) * 0.62), c, 0.42);
}
vec3 osPalRoleRim(float t, VisualUniforms u) {
    return mix(osPalVisual(t, u), osPalRolePeak(t + 0.18, u), 0.35 + 0.35 * u.flux);
}

// Every original finishes through osOffRed. The present pass grades with the vivid saturation
// and vibrance (palette.rs), which pushes a nearly pure red past the 0.8 red share at which the
// flash limiter counts saturated red and holds it. Where green plus blue is under 0.55 of red
// (linear light), both rise by half the difference, so the graded red presents under a 0.77
// share. Near black the present dither can still split a dim red into a saturated-red byte
// triple such as (1, 0, 0), so a dim colour becomes exactly grey and a dim red loses its excess
// over green and blue, which then ramps back in (limiter-red-expire-black, design.md section 3;
// tools/shader/test-originals-red.mjs). A quality measure: the frame limiter carries the safety
// claim. Non-finite channels become 0 by a boolean select, exact on targets honouring IEEE NaN.
const float OS_GREY_BELOW = 0.006;  // below it the colour becomes exactly grey
const float OS_RED_FROM = 0.012;    // below it red is at most the larger of green and blue
const float OS_RED_FULL = 0.05;     // red's excess is whole from here, and red returned as it stands
vec3 osOffRed(vec3 c) {
    c = mix(c, vec3(0.0), notEqual(c * 0.0, vec3(0.0)));  // NaN / Inf -> 0
    c = clamp(c, vec3(0.0), vec3(16.0));
    float s = c.g + c.b, t = 0.55 * c.r;        // gated on the rounded sum and product, so a
    if (s < t) c += vec3(0.0, 0.5 * (t - s), 0.5 * (t - s));  // colour that meets the share is kept
    float m = max(c.r, max(c.g, c.b));
    if (m < OS_GREY_BELOW) return vec3(luma(c));  // three identical channels
    float p = max(c.g, c.b);
    if (c.r > p && m < OS_RED_FULL) {           // no saturated red byte from the present dither
        float w = clamp((m - OS_RED_FROM) / (OS_RED_FULL - OS_RED_FROM), 0.0, 1.0);
        c.r = w <= 0.0 ? p : p + w * (c.r - p);  // red equal to a partner below OS_RED_FROM
    }
    return c;
}

// Everything joined after this file reads the vivid set through the usual names.
#define palVisual osPalVisual
#define palRoleTrace osPalRoleTrace
#define palRoleBass osPalRoleBass
#define palRoleTreble osPalRoleTreble
#define palRolePeak osPalRolePeak
#define palRoleFog osPalRoleFog
#define palRoleRim osPalRoleRim

uniform VisualUniforms u;
vec3 feedbackTrail(vec3 col, vec2 uv, float decay, float zoom, float rotAmt) {
    float n = u.dt > 0.0 ? min(u.dt * 60.0, 4.0) : 1.0;
    vec2 q = uv - 0.5;
    q = rot2(rotAmt * n) * q;
    q *= pow(max(1.0 - zoom, 1e-4), n);
    vec2 s = q + 0.5;
    vec2 out2 = max(-s, s - 1.0);
    float inside = clamp(1.0 - 32.0 * max(max(out2.x, out2.y), 0.0), 0.0, 1.0);
    vec3 p = suppressGreenCast(PREV(s).rgb) * inside;
    float k = pow(clamp(decay, 0.0, 0.90), n);
    return suppressGreenCast(max(suppressGreenCast(col), p * k));
}
// SPDX-License-Identifier: AGPL-3.0-only
// Event Horizon.
// A slow orbit around a black hole. Every pixel's light ray is bent through the
// hole's gravity, so the thin accretion disc wraps over the top and under the
// bottom of the black shadow, a thin photon ring hugs the shadow's edge, and
// the star field and galaxy band behind it smear and multiply as the camera
// moves. The shadow edge and photon ring are closed-form in the ray's conserved
// impact parameter, so the ring stays whole at every detail level and target.
// The disc turns differentially (inner gas faster), its approaching side
// Doppler-shifted to azure and beamed bright, the receding side crimson, its
// inner edge dimmed by gravitational redshift. Hot spots orbit at their own
// Kepler rates trailing sheared tails, each beat sends an azure density wave
// out from the inner edge (it recolours the gas it passes at the light the gas
// already has, so the disc never flashes as a whole), and twin relativistic
// jets stream knots along the spin axis. The orbit follows the 32-beat speed
// profile, the disc turns at a steady beat-locked rate (no surges, so its fine
// bright streaks never sweep fast) and the roll eases every eight beats; a soft
// swell inside each beat barely heats the inner disc, the jets and the photon
// ring (nothing jumps on the kick, and the level, not the bass, sets the glow), the spectrum gently lights the
// disc ring by ring (lows inside, highs outside) and the hot spots over a
// steady base, so no clump pulses on the kick, and treble
// makes the stars glitter. The crimson side is kept a touch rose, off
// saturated red. Audio never moves the camera.
// param0 = Pull (how close the orbit is) ; param1 = Spin (disc speed) ;
// param2 = Disk Detail (streak contrast and fine structure)

const float EH_OUTER = 14.0;   // outer disc radius (horizon radius = 1)
const float EH_ISCO = 3.0;     // innermost stable orbit

// The palette, read once per pixel at fixed stops and blended locally.
struct EhPal { vec3 t0; vec3 t1; vec3 t2; vec3 t3; vec3 t4; vec3 sky; vec3 neb; };

// the disc's temperature ramp, the palette at x for x in 0.1..1 from five stops
vec3 ehTemp(EhPal P, float x) {
    float k = saturate((x - 0.1) / 0.9) * 4.0;
    vec3 c = mix(P.t0, P.t1, saturate(k));
    c = mix(c, P.t2, saturate(k - 1.0));
    c = mix(c, P.t3, saturate(k - 2.0));
    return mix(c, P.t4, saturate(k - 3.0));
}

vec3 ehHash33(vec3 p) {
    uint h = hashKey(p);
    return vec3(hashUnit(hashMix(h ^ 0x6294a626u)), hashUnit(hashMix(h ^ 0xbe633942u)),
                hashUnit(hashMix(h ^ 0xa97a7369u)));
}

float ehNoise3(vec3 p) {
    vec3 i = floor(p), f = fract(p);
    f = f * f * (3.0 - 2.0 * f);
    float a = mix(hash31(i), hash31(i + vec3(1, 0, 0)), f.x);
    float b = mix(hash31(i + vec3(0, 1, 0)), hash31(i + vec3(1, 1, 0)), f.x);
    float c = mix(hash31(i + vec3(0, 0, 1)), hash31(i + vec3(1, 0, 1)), f.x);
    float d = mix(hash31(i + vec3(0, 1, 1)), hash31(i + vec3(1, 1, 1)), f.x);
    return mix(mix(a, b, f.y), mix(c, d, f.y), f.z);
}

// value noise wrapping every `per` cells in y (per is a whole number)
float ehNoiseP(vec2 p, float per) {
    vec2 i = floor(p), f = fract(p);
    f = f * f * (3.0 - 2.0 * f);
    float y0 = mod(i.y, per), y1 = mod(i.y + 1.0, per);
    float a = hash21(vec2(i.x, y0)), b = hash21(vec2(i.x + 1.0, y0));
    float c = hash21(vec2(i.x, y1)), d = hash21(vec2(i.x + 1.0, y1));
    return mix(mix(a, b, f.x), mix(c, d, f.x), f.y);
}

// disc streak texture: x = radial, y = angle in turns times per
float ehFbmP(vec2 p, float per, int oct) {
    float v = 0.0, a = 0.5, s = 0.0;
    for (int i = 0; i < 5; ++i) {
        if (i >= oct) break;
        v += a * ehNoiseP(p, per);
        s += a;
        p *= 2.0;
        per *= 2.0;
        a *= 0.55;
    }
    return v / max(s, 1e-3);
}

// Light the disc gives off where the ray crosses it at `hit`, travelling along v.
// Returns rgb and opacity.
// a soft swell that rises and falls inside each beat and is zero on the kick,
// so audio light never jumps over large areas
float ehSwellOf(VisualUniforms u) {
    return 0.25 * u.level + 0.75 * u.bassImpact;
}
#define ehSwell ehSwellOf(u)

vec4 ehDisc(vec3 hit, vec3 v, float t, float spotClock, int oct, EhPal P, VisualUniforms u) {
    float rr = length(hit.xz);
    float ang = atan2_(hit.z, hit.x) / 6.2831853;          // turns, -0.5..0.5
    float spin = mix(0.5, 2.4, u.param1);
    float omega = spin * 0.42 * pow(EH_ISCO / rr, 1.5);     // turns of 2pi per second / 2pi
    // two time-staggered samples so the differential shear never winds up
    float tc = 6.0;
    float ph = fract(t / tc);
    float ph2 = fract(ph + 0.5);
    float w1 = 1.0 - abs(2.0 * ph - 1.0);
    float rx = log(rr) * 9.0;
    float per = 10.0;
    float a1 = (ang - omega * tc * ph / 6.2831853) * per;
    float a2 = (ang - omega * tc * ph2 / 6.2831853) * per;
    float n1 = ehFbmP(vec2(rx, a1), per, oct);
    float n2 = ehFbmP(vec2(rx + 17.3, a2), per, oct);
    float n = mix(n2, n1, w1);
    float detail = mix(0.6, 1.5, u.param2);
    // a soft contrast curve: a hard clip turned wide areas of the gas flat at
    // exactly 0 or 1, which read as painted patches
    float sx = (n - 0.5) * 1.0 * detail;
    float streak = 0.5 + 0.5 * sx * inversesqrt(1.0 + sx * sx);
    streak = streak * streak;

    // orbiting hot spots: bright plasma clumps riding the flow, each a whole
    // number of turns per clock period so the wrap is seamless; the spectrum
    // gently lifts each one over a steady base, and their sheared tails trail behind them
    float spots = 0.0;
    for (int i = 0; i < 4; ++i) {
        float fi = float(i);
        float kk = i == 0 ? 6.0 : i == 1 ? 4.0 : i == 2 ? 3.0 : 2.0;
        float ri = 3.0 * pow(0.0668 * 120.0 / kk, 0.6666667);
        float ai = fract(kk * spotClock / 120.0 + fi * 0.37 + 0.11);
        float da = fract(ang - ai + 0.5) - 0.5;              // turns, wrapped
        float al = da * 6.2831853 * rr;                       // arc length
        float tail = al < 0.0 ? 2.6 : 0.7;                    // longer behind
        float dr = rr - ri;
        float pump = 0.75 + 0.6 * bandAt(u, 0.08 + 0.2 * fi) + 0.30 * u.beat;
        spots += exp(-dr * dr * 6.0 - al * al / (tail * tail)) * pump * (1.4 - 0.18 * fi);
    }

    // a density wave rolls outward from the inner edge on every beat
    float bp = saturate(u.beatPhase);
    float rw = EH_ISCO + 0.3 + 7.5 * bp;
    float rd0 = (rr - rw) / (0.35 + 0.9 * bp);
    float ripple = exp(-rd0 * rd0) * (1.0 - bp) * (1.0 - bp) * smoothstep(0.0, 0.06, bp);

    // radial profile: sharp inner edge at the ISCO, long soft outer fade
    float prof = smoothstep(EH_ISCO - 0.35, EH_ISCO + 0.5, rr) * (1.0 - smoothstep(EH_OUTER * 0.45, EH_OUTER, rr));
    float inten = prof * pow(EH_ISCO / rr, 2.1);

    // Doppler beaming and gravitational redshift
    vec3 vdir = normalize(vec3(-hit.z, 0.0, hit.x) + vec3(1e-5, 0.0, 0.0));
    float beta = min(sqrt(0.5 / max(rr - 1.0, 0.5)), 0.7);
    float gam = 1.0 / sqrt(1.0 - beta * beta);
    float cosT = dot(vdir, -normalize(v));
    float g = sqrt(max(1.0 - 1.0 / rr, 0.0)) / (gam * (1.0 - beta * cosT));
    float beam = g * g * g;
    // soft knee on the beaming so the approaching side stays bright without
    // burning a flat white field that the limiter has to hold
    beam = mix(beam, 1.0, 0.06);
    beam = beam / (1.0 + 0.35 * max(beam - 1.0, 0.0));

    // audio: spectrum by radius, bass heats the inner edge
    float sp = bandAt(u, saturate((rr - EH_ISCO) / (EH_OUTER * 0.6 - EH_ISCO)));
    float heat = 1.0 + 0.1 * ehSwell * exp(-(rr - EH_ISCO) * 0.8) + 0.12 * u.level;
    float glow = inten * (0.35 + 1.1 * streak + 1.0 * spots + 0.1 * ripple * (0.4 + streak)) * (0.85 + 0.45 * sp) * heat;
    // the beat's density wave burns cool against the warm gas: the complementary accent
    float rdC = (rr - rw) / (0.2 + 0.35 * bp);
    float rippleC = exp(-rdC * rdC) * (1.0 - bp) * (1.0 - bp) * smoothstep(0.0, 0.06, bp) * prof;

    float temp = pow(EH_ISCO / rr, 0.6) * g;               // seen temperature
    vec3 c = ehTemp(P, 0.1 + 0.62 * temp);
    c = peakWhite(c, smoothstep(0.95, 1.6, temp));
    // blue-shifted approaching side, crimson receding side
    float blueW = smoothstep(0.9, 1.35, g) * (1.0 - 0.6 * smoothstep(1.6, 2.4, temp));
    // hue walks the long way round (gold, rose, violet, azure) so it never greys
    float cmax = max(max(c.r, c.g), c.b);
    vec3 shifted = hsv2rgb(vec3(fract(1.1 - 0.52 * blueW), 0.8, 1.0)) * cmax * (0.8 + 0.3 * blueW);
    c = mix(c, shifted, smoothstep(0.0, 0.25, blueW));
    c = mix(c, vec3(1.0, 0.16, 0.34) * (0.4 + luma(c)), 0.6 * (1.0 - smoothstep(0.45, 0.9, g)));
    vec3 rgb = c * glow * beam * 1.9;
    // the clumps burn hotter than the gas around them
    rgb += peakWhite(c, 0.25) * spots * (0.2 + 0.8 * streak) * prof * pow(EH_ISCO / rr, 1.1) * beam * (1.0 + 0.6 * sp);
    // the wave recolours the gas it passes at the light it already has, so it
    // reads as a travelling azure band rather than a flash of the whole disc
    vec3 cool = vec3(0.3, 0.85, 1.7);
    rgb = mix(rgb, atLuma(cool, max(luma(rgb), 1e-4)), saturate(rippleC * 0.7 + 0.55 * u.beat * exp(-(rr - EH_ISCO) * 0.3)));
    float alpha = saturate(prof * (0.55 + 0.45 * streak));
    return vec4(rgb, alpha);
}

// The sky behind the hole along direction d: stars and a faint galaxy band.
vec3 ehSky(vec3 d, float pxa, float t, int layers, bool clouds, EhPal P, VisualUniforms u) {
    vec3 nG = normalize(vec3(0.35, 1.0, 0.28));
    float lat = dot(d, nG);
    float band = exp(-lat * lat * 22.0);
    vec3 col = P.sky * 0.012;
    if (clouds) {
        float cl = ehNoise3(d * 3.2) * 0.6 + ehNoise3(d * 8.5 + 3.1) * 0.4;
        float dust = smoothstep(0.45, 0.7, ehNoise3(d * 6.0 + 9.7));
        col += P.neb * 0.022 * band * (0.2 + cl) * (1.0 - 0.8 * dust);
        col += vec3(0.4, 0.5, 1.0) * 0.06 * band * cl * cl * (1.0 - 0.85 * dust);
    }
    float tw = 0.85 + 0.3 * u.level;
    for (int l = 0; l < 2; ++l) {
        if (l >= layers) break;
        float sc = l == 0 ? 70.0 : 170.0;
        vec3 q = d * sc;
        vec3 ci = floor(q);
        float h = hash31(ci + float(l) * 31.0);
        float thr = l == 0 ? mix(0.975, 0.955, band) : mix(0.992, 0.975, band);
        if (h > thr) {
            vec3 sp = normalize(ci + 0.25 + 0.5 * ehHash33(ci + 7.0)) * sc;
            float dd = length(q - sp) / sc;
            float mag = pow((h - thr) / (1.0 - thr), 3.0);
            float rad = pxa * (0.7 + 0.9 * mag);
            float s = exp(-dd * dd / (rad * rad)) * (0.05 + 3.5 * mag) + mag * 0.06 * exp(-dd / (pxa * 3.0));
            float twk = 0.7 + 0.3 * sin(t * (1.5 + 4.0 * h) + h * 50.0);
            vec3 sc3 = mix(vec3(0.75, 0.85, 1.0), vec3(1.0, 0.85, 0.65), hash31(ci + 3.0));
            col += sc3 * s * twk * tw * (l == 0 ? 1.0 : 0.45);
        }
    }
    return col;
}

vec3 osBody(vec2 uv, VisualUniforms u) {
    vec2 p = centered(uv, u.resolution);
    p.y = -p.y;
    float detail = osDetail(u);
    int steps = osSteps(90.0, 160.0, detail);
    int oct = osSteps(2.0, 4.0, detail);
    int layers = osSteps(1.0, 2.0, detail);
    float t = mod(u.time, 600.0);

    // its own palette under the vivid tour too: the tour's whole-frame cross-fade
    // moved every pixel's light together and the flash limiter held patches
    EhPal P;
    P.t0 = osPalCalm(0.1, 12, u);
    P.t1 = osPalCalm(0.325, 12, u);
    P.t2 = osPalCalm(0.55, 12, u);
    P.t3 = osPalCalm(0.775, 12, u);
    P.t4 = osPalCalm(1.0, 12, u);
    P.sky = osPalCalm(0.06, 12, u);
    P.neb = osPalCalm(0.3, 12, u);
    vec3 ringBase = osPalCalm(0.75, 12, u);

    // camera: a slow orbit following the speed profile, gentle eased roll
    vec2 fl = osFlight(u, 0.05, 0.0);
    float phi = mod(fl.x, 6.2831853) + 0.6;
    float elev = 0.19 + 0.11 * sin(mod(fl.x * 0.37, 6.2831853));
    float camR = mix(20.0, 13.0, u.param0);
    vec3 ro = camR * vec3(cos(elev) * cos(phi), sin(elev), cos(elev) * sin(phi));
    float focal = 1.9;
    vec3 rd = osCamera(ro, vec3(0.0, -0.4, 0.0), 0.14 + osBank(u, 0.04), focal, p);
    float pxa = 2.0 / max(u.resolution.y, 1.0) / focal;

    // the gas turns at a steady beat-locked rate: surges made its fine bright
    // streaks sweep fast enough that the flash limiter held them as flat patches
    float spin = mix(0.5, 2.4, u.param1);
    float clock = 0.5 * (u.beatCount + saturate(u.beatPhase));
    float discT = mod(clock, 600.0);
    float spotClock = mod(clock * spin, 120.0);

    // impact parameter: conserved along the ray, so the shadow edge and photon
    // ring come from it directly instead of from the marched path
    float bImp = length(cross(ro, rd));
    const float EH_BC = 2.5980762;   // critical impact parameter, 1.5 * sqrt(3)
    float pxB = camR * pxa;          // one pixel in impact-parameter units

    // trace the bent ray: x'' = -1.5 h^2 x / r^5 (horizon radius 1)
    vec3 pos = ro;
    vec3 v = rd;
    vec3 hc = cross(pos, v);
    float h2 = dot(hc, hc);
    vec3 col = vec3(0.0);
    float trans = 1.0;
    vec3 hazeCol = mix(P.t1, P.t2, 0.778) * (1.0 + 0.08 * ehSwell);
    float minR = 1e3;
    bool escaped = false;
    for (int i = 0; i < 160; ++i) {
        if (i >= steps) break;
        float r = length(pos);
        if (r < 1.0) break;   // fell through the horizon
        if (r > camR + 6.0 && dot(pos, v) > 0.0) { escaped = true; break; }
        minR = min(minR, r);
        float dt = clamp(0.085 * (r - 0.6), 0.03, 2.0);
        // velocity Verlet keeps the bending accurate with few steps
        vec3 vh = v - 0.75 * h2 * pos / (r * r * r * r * r) * dt;
        vec3 np = pos + vh * dt;
        float r1 = max(length(np), 0.5);
        vec3 nv = vh - 0.75 * h2 * np / (r1 * r1 * r1 * r1 * r1) * dt;
        if (pos.y * np.y < 0.0 && trans > 0.02) {
            float f = pos.y / (pos.y - np.y);
            vec3 hit = mix(pos, np, f);
            float rr = length(hit.xz);
            if (rr > EH_ISCO - 0.4 && rr < EH_OUTER) {
                vec4 e = ehDisc(hit, nv, discT, spotClock, oct, P, u);
                col += trans * e.rgb;
                trans *= 1.0 - e.a;
            }
        }
        // thin hot haze hugging the disc, brighter on the approaching side
        float rxz = length(pos.xz);
        float hz = exp(-abs(pos.y) * 3.5) * smoothstep(2.4, 3.6, rxz) * (1.0 - smoothstep(5.0, EH_OUTER, rxz));
        if (hz > 0.002) {
            vec3 td = vec3(-pos.z, 0.0, pos.x) / max(rxz, 1e-3);
            float side = 1.0 + 0.9 * dot(td, -normalize(v));
            col += trans * hazeCol * hz * sq(EH_ISCO / max(rxz, 2.0)) * side * dt * 0.014;
        }
        pos = np;
        v = nv;
    }

    // Sky: rays that left, and rays still circling when the step budget ran
    // out, see the sky along their last direction; the shadow edge itself is
    // the smooth impact-parameter test, so it never depends on step count.
    float r = length(pos);
    float skyW = smoothstep(EH_BC - 1.5 * pxB, EH_BC + 1.5 * pxB, bImp) * (r > 1.0 ? 1.0 : 0.0);
    if (escaped || r > 1.0) {
        col += trans * skyW * ehSky(normalize(v), pxa, t, layers, detail > 0.4, P, u);
    }

    // relativistic jets along the spin axis, integrated in closed form along the
    // camera ray; knots stream outward on the speed profile and bass pumps them
    vec2 rxz = rd.xz;
    float A = max(dot(rxz, rxz), 0.04);
    float sS = max(-dot(ro.xz, rxz) / A, 0.0);
    vec3 cp = ro + rd * sS;
    float jy = abs(cp.y);
    float jw = 0.2 + 0.1 * jy;                    // soft sheath
    float jc = 0.045 + 0.022 * jy;                // hot core
    float dm2 = dot(cp.xz, cp.xz);
    float jetLine = (exp(-dm2 / (jw * jw)) * 0.6 + exp(-dm2 / (jc * jc)) * 1.6) / sqrt(A);
    float knots = 0.5 + 0.5 * sin(jy * 0.85 - mod(clock * 2.2, 6.2831853));
    knots = 0.35 + 0.65 * knots * knots * knots;
    float jetI = jetLine * smoothstep(2.7, 4.6, jy) * exp(-jy * 0.12) * knots;
    jetI *= (0.55 + 0.35 * u.beat + 0.2 * u.level) * (0.8 + 0.25 * saturate(fl.y - 1.0));
    vec3 jetCol = mix(vec3(0.3, 0.6, 1.7), vec3(0.8, 0.35, 1.7), smoothstep(4.0, 12.0, jy));
    jetCol = mix(jetCol, vec3(1.2, 1.6, 2.4), exp(-dm2 / (jc * jc)) * 0.5);
    col += jetCol * jetI * 0.22 * (cp.y < 0.0 ? trans * trans : 1.0);

    // photon ring: a thin hot line just outside the shadow edge plus a soft halo,
    // both closed-form in the impact parameter; the front of the disc hides it
    float ringHeat = 1.0 + 0.35 * u.beat + 0.15 * u.level;
    vec3 ringCol = peakWhite(ringBase, 0.5);
    float db = bImp - EH_BC;
    float rw = max(0.03, 1.1 * pxB);
    float ringLine = exp(-max(db, 0.0) / rw) * smoothstep(-1.5 * pxB, 0.5 * pxB, db);
    float ringHalo = exp(-max(db, 0.0) * 7.0) * smoothstep(-2.0 * pxB, 0.0, db);
    col += trans * (ringCol * ringLine * 1.1 + P.t2 * ringHalo * 0.12) * ringHeat;
    // keep the reds a touch rose rather than pure red, so the crimson side's
    // moving streaks never read as saturated-red flicker
    // (move red into green and blue in their own ratio at equal luminance, so orange
    // stays amber, crimson rose, and the picture keeps its brightness)
    float redDeficit = max(1.0 * col.r - col.g - col.b, 0.0);
    float toG = (col.g + 0.02 * col.r) / (col.g + col.b + 0.04 * col.r + 1e-6);
    float wGB = 0.7152 * toG + 0.0722 * (1.0 - toG);
    float cutR = wGB / (0.2126 + wGB);
    col.r -= redDeficit * cutR;
    col.g += redDeficit * (1.0 - cutR) * toG;
    col.b += redDeficit * (1.0 - cutR) * (1.0 - toG);
    return col; // LINEAR HDR — post chain tonemaps
}

// Reds stay off saturated red through the vivid present (common.glsl).
vec3 visual(vec2 uv, VisualUniforms u) { return osOffRed(osBody(uv, u)); }

in vec2 vUV;
layout(location=0) out vec4 fragColor;
void main() {
    fragColor = vec4(suppressGreenCast(visual(vUV, u)), 1.0);
}
