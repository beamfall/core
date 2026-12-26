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
// Glyph.
// A monumental spectral sigil, machined from dark lathe-turned metal and
// extruded in depth: broken concentric rings whose segments push forward like a
// 3D equalizer, a notched outer crown and a blazing core lens. The core sits
// just behind the plane, so its warm light pours out through every gap in the
// rings as volumetric shafts and pools on a brushed back plate, silhouetting
// the sigil; the segments' inlays answer in a cool complementary glow. The
// camera drifts in a slow orbit on the shared speed profile. Light follows
// the smoothed level with a light touch of the upper spectrum in the segment
// depth; no kick or build brightens the core, crown or shafts, so the sigil
// glows steadily inside the flash budget. Audio never drives the camera.
// The palette is read without its per-frame centroid nudge and held at one
// mean luma, so the palette tour recolours the scene without brightening or
// darkening the whole frame.
// param0 = Rings ; param1 = Rotation ; param2 = Glyph Density

const float GY_R0 = 0.52;    // first ring radius
const float GY_SP = 0.165;   // ring spacing
const float GY_TH = 0.052;   // ring half-thickness, radial
const float GY_BACK = 0.07;  // how far every segment reaches behind the plane
const float GY_ROUT = 1.78;  // crown radius
const float GY_PLATE = -1.15; // back plate depth
const vec3 GY_LIGHT = vec3(0.0, 0.0, -0.55);

// The palette read once at five stops, blended locally.
struct GyPal { vec3 c0; vec3 c1; vec3 c2; vec3 c3; vec3 c4; };

// The palette stops are read without the per-frame centroid nudge: the raw
// centroid jumps from hop to hop and would flicker every inlay at once.
GyPal gyPalLoad(VisualUniforms u) {
    GyPal P;
    float cn = u.palette.x >= 0.0 ? 0.0 : 0.08 * u.spectralCentroid;
    P.c0 = palVisual(0.0 - cn, u);
    P.c1 = palVisual(0.26 - cn, u);
    P.c2 = palVisual(0.52 - cn, u);
    P.c3 = palVisual(0.78 - cn, u);
    P.c4 = palVisual(0.999 - cn, u);
    // the palette tour's crossfades keep one overall brightness: the five
    // stops are scaled together to a fixed mean luma, so a tour step changes
    // the colours but never brightens or darkens the whole frame
    float gl = 0.2 * (luma(P.c0) + luma(P.c1) + luma(P.c2) + luma(P.c3) + luma(P.c4));
    float gk = clamp(0.32 / max(gl, 1e-3), 0.4, 3.0);
    P.c0 *= gk; P.c1 *= gk; P.c2 *= gk; P.c3 *= gk; P.c4 *= gk;
    return P;
}

vec3 gyPal(GyPal P, float t) {
    t = fract(t) * 4.0;
    vec3 c = mix(P.c0, P.c1, smoothstep(0.0, 1.0, t));
    c = mix(c, P.c2, smoothstep(1.0, 2.0, t));
    c = mix(c, P.c3, smoothstep(2.0, 3.0, t));
    return mix(c, P.c4, smoothstep(3.0, 4.0, t));
}

vec3 gySat(vec3 c, float k) {
    float l = dot(c, vec3(0.2126, 0.7152, 0.0722));
    return max(mix(vec3(l), c, k), 0.0);
}

// Dash count of ring k.
float gyDashes(float k, float density) { return density + 4.0 * k; }

// Ring k's rotation: alternate directions, slower outward.
float gyRingRot(float k, float spin) {
    float dir = mod(k, 2.0) < 0.5 ? 1.0 : -1.0;
    return dir * spin * (1.0 - 0.07 * k) + k * 0.71;
}

// Depth of dash j of ring k from the spectrum: the ring spans the spectrum
// mirrored left/right, upper bins only (the kick-driven low bins would make
// every dash jump at once).
float gyDepth(float k, float j, float n, VisualUniforms u) {
    float f = abs(fract((j + 0.5) / n) * 2.0 - 1.0);
    int bi = int(clamp(30.0 + f * 27.0 + k, 0.0, 63.0));
    float b = mix(saturate(u.level), band(u, bi), 0.78);

    return 0.27 + 0.061 * saturate(u.level) + 0.078 * b + 0.07 * osCalmBeat(u);

}

// One dash: ring k, cell j (any integer, wrapped).
float gyDash(vec2 q, float z, float k, float j, float n, float rot, VisualUniforms u) {
    float jw = mod(j, n);
    float ac = (jw + 0.5) * 6.2831853 / n + rot;
    vec2 l = rot2(ac) * q;   // l.x radial, l.y tangential
    float rk = GY_R0 + k * GY_SP;
    float h = gyDepth(k, jw, n, u);
    float halfArc = rk * 3.14159265 / n * 0.74;
    vec3 c = vec3(l.x - rk, l.y, z - 0.5 * (h - GY_BACK));
    return osBox(c, vec3(GY_TH, halfArc, 0.5 * (h + GY_BACK))) - 0.006;
}

// Nearest ring and its neighbour, each with its nearest dash and neighbour.
// r and a are the point's polar coordinates in the sigil plane.
float gyRings(vec3 p, float r, float a, vec4 sp, VisualUniforms u) {
    float x = (r - GY_R0) / GY_SP;
    float k0 = clamp(floor(x + 0.5), 0.0, sp.x - 1.0);
    float k1 = clamp(k0 + (x > k0 ? 1.0 : -1.0), 0.0, sp.x - 1.0);
    float d = 1e3;
    for (int i = 0; i < 2; i++) {
        float k = i == 0 ? k0 : k1;
        // the neighbour ring cannot be nearer than its radial gap
        if (i == 1 && (k1 == k0 || d < abs(r - GY_R0 - k * GY_SP) - GY_TH - 0.006)) break;
        float n = gyDashes(k, sp.z);
        float rot = gyRingRot(k, sp.y);
        float ca = (a - rot) * n / 6.2831853 - 0.5;
        float j0 = floor(ca + 0.5);
        float j1 = j0 + (ca > j0 ? 1.0 : -1.0);
        d = min(d, gyDash(p.xy, p.z, k, j0, n, rot, u));
        // the neighbour dash lies beyond this cell's edge
        float edge = r * sin(min((0.5 - abs(ca - j0)) * 6.2831853 / n, 1.5));
        if (d > edge * 0.9) d = min(d, gyDash(p.xy, p.z, k, j1, n, rot, u));
    }
    return d;
}

// Notched crown, a thin outer halo ring and the core lens.
float gyCrown(vec3 p, float r, float a0, float spin, out float m) {
    vec2 w = vec2(abs(r - GY_ROUT) - 0.12, abs(p.z) - 0.16);
    float crown = min(max(w.x, w.y), 0.0) + length(max(w, 0.0)) - 0.01;
    // 48 notches cut into the front face; a cut only makes the crown farther,
    // so away from it the plain ring is a safe bound
    if (crown < 0.05) {
        float a = a0 - spin * 0.25;
        float cell = 6.2831853 / 48.0;
        float an = (fract(a / cell) - 0.5) * cell;
        vec3 nq = vec3(r * sin(an), r - GY_ROUT - 0.11, p.z - 0.16);
        crown = max(crown, -osBox(nq, vec3(0.028, 0.07, 0.06)));
    }
    // inner bevel step
    vec2 w2 = vec2(abs(r - GY_ROUT + 0.17) - 0.035, abs(p.z + 0.02) - 0.1);
    crown = min(crown, min(max(w2.x, w2.y), 0.0) + length(max(w2, 0.0)) - 0.006);
    // halo ring well outside
    vec2 w3 = vec2(abs(r - 2.45) - 0.025, abs(p.z + 0.25) - 0.03);
    float halo = min(max(w3.x, w3.y), 0.0) + length(max(w3, 0.0));
    float core = length(p - vec3(0.0, 0.0, -0.05)) - 0.26;
    m = crown < halo ? 1.0 : 2.0;
    float d = min(crown, halo);
    if (core < d) { m = 3.0; d = core; }
    return d;
}

// Open (> 0) or solid (< 0) at a point q of the sigil's plane: what the core
// light sees. Everything outside the crown's inner edge counts as solid.
float gyGap(vec2 q, vec4 sp) {
    float r = length(q);
    float x = (r - GY_R0) / GY_SP;
    float k = floor(x + 0.5);
    float open = min(GY_ROUT - 0.2 - r, r - GY_R0 + GY_TH + 0.01);
    if (open < 0.0) return open;
    if (k < 0.0 || k > sp.x - 1.0) return open;
    float a = atan2_(q.y, q.x);
    float rk = GY_R0 + k * GY_SP;
    float n = gyDashes(k, sp.z);
    float da = abs(fract((a - gyRingRot(k, sp.y)) * n / 6.2831853) - 0.5);
    float tang = (da - 0.37) * 6.2831853 * rk / n;
    return min(open, max(abs(r - rk) - GY_TH, tang));
}

float gyMap(vec3 p, vec4 sp, VisualUniforms u, out float m) {
    float r = length(p.xy);
    float a = atan2_(p.y, p.x);
    float d = gyCrown(p, r, a, sp.y, m);
    // the rings only exist in a slab around the plane
    float slab = max(abs(p.z - 0.36) - 0.44, abs(r - 1.0) - 0.62);
    if (slab < d) {
        float dr = max(slab, gyRings(p, r, a, sp, u));
        if (dr < d) { m = 0.0; d = dr; }
    }
    return d;
}

vec3 gyNormal(vec3 p, vec4 sp, VisualUniforms u) {
    float m;
    vec2 e = vec2(0.0015, -0.0015);
    vec3 n = e.xyy * gyMap(p + e.xyy, sp, u, m) + e.yyx * gyMap(p + e.yyx, sp, u, m) +
             e.yxy * gyMap(p + e.yxy, sp, u, m) + e.xxx * gyMap(p + e.xxx, sp, u, m);
    float l = length(n);
    return l > 1e-6 ? n / l : vec3(0.0, 0.0, 1.0);
}

// Ray / sphere at the origin: entry and exit distances, entry clamped to 0;
// (1, 0) on a miss so every loop over the span is empty.
vec2 gySphere(vec3 ro, vec3 rd, float r) {
    float b = dot(ro, rd);
    float h = b * b - dot(ro, ro) + r * r;
    if (h < 0.0) return vec2(1.0, 0.0);
    h = sqrt(h);
    return vec2(max(-b - h, 0.0), -b + h);
}

// Where the core's light through point s crosses the sigil plane (s in front).
vec2 gyProject(vec3 s) { return s.xy * (-GY_LIGHT.z / max(s.z - GY_LIGHT.z, 1e-3)); }

// Local frame of the nearest dash: radial and tangential offsets, its half
// arc and its ring index.
vec4 gyDashLocal(vec2 q, vec4 sp) {
    float r = length(q);
    float k = clamp(floor((r - GY_R0) / GY_SP + 0.5), 0.0, sp.x - 1.0);
    float n = gyDashes(k, sp.z);
    float rot = gyRingRot(k, sp.y);
    float j = floor((atan2_(q.y, q.x) - rot) * n / 6.2831853);
    float ac = (j + 0.5) * 6.2831853 / n + rot;
    vec2 l = rot2(ac) * q;
    float rk = GY_R0 + k * GY_SP;
    return vec4(l.x - rk, l.y, rk * 3.14159265 / n * 0.74, k);
}

// Studio reflection for the metal: a cool softbox overhead, a warm bounce
// from the core's side and near black elsewhere.
vec3 gyEnv(vec3 rf, vec3 warm, vec3 cool) {
    float box = smoothstep(0.35, 0.75, rf.y) * (1.0 - smoothstep(0.3, 0.95, abs(rf.x)));
    float strip = smoothstep(0.86, 0.98, rf.x) * 0.6;
    return cool * (box * 0.55 + strip) + warm * 0.25 * (1.0 - smoothstep(-0.8, 0.2, rf.z));
}

vec3 osBody(vec2 uv, VisualUniforms u) {
    vec2 p = centered(uv, u.resolution) * mix(1.0, 1.22, smoothstep(1.0, 1.9, u.resolution.y / u.resolution.x));
    p.y = -p.y;
    float detail = osDetail(u);

    float rings = floor(mix(4.0, 7.0, u.param0) + 0.5);
    float density = floor(mix(10.0, 26.0, u.param2) + 0.5);
    // a steady clock: the speed profile no longer surges the spin or orbit
    vec2 fl = osFlight(u, 2.5, -1.0);
    float ph = mod(fl.x, 2400.0);
    float spin = ph * mix(0.002, 0.016, u.param1);
    vec4 sp = vec4(rings, spin, density, 0.0);

    // slow orbit; the speed profile sets how fast it turns
    float orb = ph * 0.02;
    float yaw = 0.62 * sin(orb) + 0.18 * sin(orb * 0.43 + 1.0);
    float pitch = 0.22 * sin(orb * 0.71 + 0.6);
    float dist = 3.89 - 0.24 * sin(orb * 0.37 + 2.0);
    vec3 ro = dist * vec3(sin(yaw) * cos(pitch), sin(pitch), cos(yaw) * cos(pitch));
    float roll = osBank(u, 0.015);
    vec3 rd = osCamera(ro, vec3(0.0, 0.0, 0.0), roll, 1.55, p);

    // light colours: a warm core against cool inlays and rims
    // the hues hold their place in the palette (no build shift); every eight
    // beats the inlays ease a little to a new place in it
    GyPal P = gyPalLoad(u);
    float build = 0.0;

    float b8 = (u.beatCount + saturate(u.beatPhase)) / 8.0;
    float k8 = floor(b8);
    float inHue = 0.05 * mix(sin(k8 * 2.39996), sin((k8 + 1.0) * 2.39996), smoothstep(0.0, 1.0, b8 - k8));
    vec3 warm = gyPal(P, 0.15 + 0.06 * build);
    vec3 ember = gyPal(P, 0.04);
    vec3 cool = gyPal(P, 0.78);
    vec3 deep = gyPal(P, 0.97);
    // the beat ring: a front that runs out through the rings on every beat
    float cBeat = osCalmBeat(u), bw = saturate(u.beatPhase) * (rings + 1.5) - 0.5;
    float bwAmp = 0.25 * cBeat + 0.15 * u.bassImpact;
    vec3 coreCol = peakWhite(warm, 0.37);
    float lv = saturate(u.level);
    float corePow = 1.3 + 0.05 * lv + 0.35 * cBeat;
    float lensPow = 1.2 + 0.05 * lv + 0.35 * cBeat;
    // the light that fills the frame only breathes with the smoothed level
    float fillPow = 1.25 + 0.04 * lv;


    // march only the slab that holds geometry, clipped by the bounding sphere
    vec2 bs = gySphere(ro, rd, 2.52);
    float pxa = 2.0 / (max(u.resolution.y, 1.0) * 1.55);   // pixel footprint per unit distance
    float zA = (0.82 - ro.z) / (abs(rd.z) > 1e-4 ? rd.z : -1e-4);
    float zB = (-0.32 - ro.z) / (abs(rd.z) > 1e-4 ? rd.z : -1e-4);
    float t = max(bs.x, min(zA, zB));
    float tEnd = min(bs.y, max(zA, zB));
    int n = osSteps(13.0, 52.0, detail);
    float m = -1.0;
    bool hit = false;
    for (int i = 0; i < 52; i++) {
        if (i >= n || t > tEnd) break;
        float mm;
        float d = gyMap(ro + rd * t, sp, u, mm);
        if (d < 0.0015 * t) { hit = true; m = mm; break; }
        t += d * 0.92;
    }

    vec3 col;
    float tHit = 1e3;
    if (!hit) {
        // brushed back plate, lit by the core in a warm pool
        float tp = rd.z < -1e-4 ? (GY_PLATE - ro.z) / rd.z : 1e3;
        col = deep * 0.002;
        if (tp < 60.0) {
            vec3 pp = ro + rd * tp;
            vec3 toL = GY_LIGHT - pp;
            float l2 = max(dot(toL, toL), 1e-3);
            float pr = length(pp.xy);
            float irr = toL.z / (l2 * sqrt(l2));
            // concentric machining and engraved ticks catch the light
            // fade the grooves out before they get finer than a pixel
            float fp = tp * pxa / max(-rd.z, 0.15);
            float lathe = 1.0 + 0.3 * sin(pr * 140.0) * saturate(1.5 - fp * 60.0);
            float pa = atan2_(pp.y, pp.x) / 6.2831853 + 0.5;
            float tick = aaLineCyclic(pa * 96.0, 0.06) * aaLine(pr - 2.9, 0.08);
            float ring = aaLine(pr - 3.25, 0.006) + aaLine(pr - 2.75, 0.004);
            vec3 pool = warm * exp(-pr * 1.2) + deep * 0.25;
            col += pool * fillPow * irr * 0.3 * lathe;
            // glossy streak: the core's reflection smeared along the grooves
            vec3 rf = reflect(rd, vec3(0.0, 0.0, 1.0));
            float g = saturate(dot(rf, normalize(toL)));
            col += warm * fillPow * pow(g, 18.0) * 0.5 * lathe;
            col += cool * (tick + ring) * irr * 1.4 * (0.85 + 0.15 * lv);
            col *= exp(-0.02 * tp);
        }
    } else {
        tHit = t;
        vec3 pos = ro + rd * t;
        vec3 nor = gyNormal(pos, sp, u);
        vec3 v = -rd;
        vec3 toL = GY_LIGHT - pos;
        float ll = max(length(toL), 1e-3);
        vec3 ldir = toL / ll;
        // core light: soft falloff, no shadow (it hides behind the plane)
        float dif = saturate(dot(nor, ldir));
        vec3 lcore = warm * corePow * dif * 0.9 / (0.3 + ll * ll * ll * 6.0);
        vec3 kdir = normalize(vec3(-0.6, 0.7, 0.8));
        vec3 rf = reflect(-v, nor);
        float fres = pow(1.0 - saturate(dot(nor, v)), 4.0);
        float spec = pow(saturate(dot(rf, kdir)), 70.0);
        float pr = length(pos.xy);
        // lathe finish: concentric grooves break up the reflections
        float lathe = 1.0 - 0.3 * sin(pr * 260.0) * saturate(1.5 - t * pxa * 120.0);
        vec3 metal = vec3(0.010, 0.011, 0.014);
        col = metal * (0.3 + saturate(dot(nor, kdir)));
        if (m > 0.5) {
            col += (gyEnv(rf, warm, vec3(0.75, 0.82, 1.0)) * 0.22 + vec3(0.9, 0.93, 1.0) * spec * 0.7) * lathe;
            col += cool * fres * 0.3;
            col += lcore;
        }
        if (m < 0.5) {
            // segment: dark anodised metal with an emissive inlay that glows
            // with its depth. Each ring sits at its own place on the palette's
            // cool side and the dashes scatter a little round it.
            vec4 l = gyDashLocal(pos.xy, sp);
            float depth = saturate((pos.z - 0.02) / 0.6);
            float face = smoothstep(0.7, 0.95, nor.z);
            float ins = (1.0 - smoothstep(0.0, 0.012, max(abs(l.x) - GY_TH * 0.45, abs(l.y) - l.z * 0.72)));
            float nd = gyDashes(l.w, sp.z);
            float jd = mod(floor((atan2_(pos.y, pos.x) - gyRingRot(l.w, sp.y)) * nd / 6.2831853), nd);
            float jh = hash21(vec2(jd, l.w));
            float eh = 0.46 + 0.36 * l.w / max(sp.x - 1.0, 1.0) + 0.06 * jh + 0.3 * inHue;

            vec3 ec = gySat(gyPal(P, clamp(eh, 0.4, 0.86)), 1.3);
            // the beat front lights each ring as it passes and warms it to gold
            float wv = bwAmp * (0.4 + 0.6 * exp(-2.5 * (l.w - bw) * (l.w - bw)));
            ec = mix(ec, atLuma(gySat(gyPal(P, 0.22 + 0.03 * l.w), 1.5), max(luma(ec), 1e-4)), saturate(0.65 * wv));
            // the tallest segments run white hot
            vec3 eh2 = peakWhite(ec, smoothstep(0.7, 1.0, depth) * 0.45);
            col += eh2 * face * ins * (0.55 + 1.1 * depth + 0.35 * wv);
            // the sides: dark coloured film, the inlay's light spilling down
            // from the face and the core's warm light on the inner walls
            float side = 1.0 - face;
            vec3 film = mix(deep * 0.5, ec, 0.3 + 0.5 * fres) * mix(0.2, 0.6, face);
            float grz = saturate(1.0 - t * pxa * 160.0);
            col += (gyEnv(rf, warm, film) * (0.22 + 0.25 * face) + ec * spec * 0.5) * mix(1.0, lathe, grz * face);
            col += vec3(0.9, 0.93, 1.0) * spec * 0.35 * face * lathe;
            float lz = max(gyDepth(l.w, jd, nd, u) - pos.z, 0.0);   // below the dash top
            float lip = side * (1.0 - smoothstep(0.0, 0.035, lz));
            col += ec * lip * (0.2 + 0.35 * depth + 0.08 * wv);
            col += ec * side * (1.0 - smoothstep(0.0, 0.3, lz)) * (0.015 + 0.05 * depth);
            col += lcore * mix(0.55, 1.0, side);
            col += warm * face * (1.0 - ins) * lv * 0.015;
            // contact shadow at the base
            col *= mix(0.3, 1.0, saturate((pos.z + 0.07) / 0.25));
        } else if (m < 1.5) {
            // crown: engraved glowing channel along its face
            float groove = aaLine(pr - GY_ROUT + 0.02, 0.01) * step(0.15, pos.z);
            col += gySat(gyPal(P, 0.72 + inHue * 0.5), 1.2) * groove * (1.6 + 0.1 * lv + 0.45 * u.beat);
        } else if (m < 2.5) {
            // halo: a dark band with a thin emissive line that runs round it
            float a01 = atan2_(pos.y, pos.x) / 6.2831853 + 0.5;
            float run = 0.5 + 0.5 * sin(a01 * 37.699112 - u.time * 0.12);
            col *= 0.4;
            col += mix(cool, warm, run) * smoothstep(0.85, 1.0, nor.z)
                 * (0.12 + (0.4 + 0.1 * lv + 0.3 * u.beat) * run * run);
        } else {
            // core lens: hot centre, coloured iris rings
            float c = saturate(dot(nor, v));
            float iris = 0.5 + 0.5 * sin(c * 26.0 - u.time * 0.2);
            col = coreCol * lensPow * (0.25 + 2.2 * pow(c, 8.0)) * (0.55 + 0.45 * iris)
                + ember * (0.3 + 1.2 * fres) * (1.0 - pow(c, 8.0));
        }
    }

    // volumetric shafts: light from the core escapes through the gaps; a point
    // in front of the plane is lit when its line back to the core crosses the
    // plane in a gap. Samples are equi-angular about the core, so they bunch
    // where the light is strong and the estimate stays smooth.
    vec2 vb = gySphere(ro, rd, 3.2);
    float ta = vb.x;
    float tb = min(min(tHit, vb.y), rd.z < -1e-3 ? ro.z / -rd.z : 1e3);
    if (tb > ta) {
        float del = dot(GY_LIGHT - ro, rd);
        float dd = max(length(ro + rd * del - GY_LIGHT), 0.03);
        float tha = atan((ta - del) / dd);
        float thb = atan((tb - del) / dd);
        int vs = osSteps(3.0, 9.0, detail);
        float jit = 0.5;
        float hstep = 0.5 * (thb - tha) / float(vs);
        vec3 acc = vec3(0.0);
        for (int i = 0; i < 9; i++) {
            if (i >= vs) break;
            float th = mix(tha, thb, (float(i) + jit) / float(vs));
            vec3 s = ro + rd * (del + dd * tan(th));
            vec2 q = gyProject(s);
            // filter the gap mask over this sample's footprint on the plane,
            // so sparse samples blend instead of dithering
            vec2 qa = gyProject(ro + rd * (del + dd * tan(max(th - hstep, -1.55))));
            vec2 qb = gyProject(ro + rd * (del + dd * tan(min(th + hstep, 1.55))));
            float w = clamp(0.6 * length(qb - qa), 0.012, 0.4);
            float vis = smoothstep(-w, w, gyGap(q, sp));
            float kq = saturate((length(q) - GY_R0) / (GY_SP * 6.0));
            acc += mix(warm, ember, kq) * vis;
        }
        // dusty beams: streaks radiating from the core on screen, drifting
        // outward, looked up once per ray so they stay smooth
        vec3 fw = normalize(-ro);
        vec3 rt = normalize(cross(fw, vec3(sin(roll), cos(roll), 0.0)));
        vec3 off = ro + rd * del - GY_LIGHT;
        vec2 so = vec2(dot(off, rt), dot(off, cross(rt, fw)));
        float r0 = length(so);
        vec2 dir = so / max(r0, 1e-4);
        float drift = r0 * 0.5 - ph * 0.03;
        float n1 = vnoise(dir * 11.0 + vec2(drift, 3.1));
        float n2 = vnoise(dir * 27.0 + vec2(5.7, drift * 1.4));
        float sm = smoothstep(0.42, 1.0, n1 * 0.65 + n2 * 0.45);
        float smoke = 0.05 + 3.4 * sm;
        // each beam takes its own hue between the palette's warm stops
        float bh = 0.03 + 0.42 * smoothstep(0.25, 0.8, vnoise(dir * 4.0 + vec2(1.3, ph * 0.004))) + 0.06 * build;
        vec3 bt = gySat(gyPal(P, bh), 1.35);
        float al = dot(acc, vec3(0.2126, 0.7152, 0.0722));
        acc = mix(acc, al * bt * 1.6, 0.7);
        // thinner in front of the sigil, so its face stays crisp
        col += fillPow * smoke * acc * (thb - tha) / (dd * float(vs)) * (hit ? 0.07 : 0.13);
    }
    // bloom around the core where the view passes close to it
    float tc = max(dot(GY_LIGHT * 0.1 - ro, rd), 0.0);
    float dc = length(ro + rd * tc - GY_LIGHT * 0.1);
    col += coreCol * corePow * 0.004 / (0.01 + dc * dc);

    return col; // LINEAR HDR — post chain tonemaps
}

// Reds stay off saturated red through the vivid present (common.glsl).
vec3 visual(vec2 uv, VisualUniforms u) { return osOffRed(osBody(uv, u)); }

in vec2 vUV;
layout(location=0) out vec4 fragColor;
void main() {
    fragColor = vec4(suppressGreenCast(visual(vUV, u)), 1.0);
}
