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
// Ripple.
// High-speed drop photography, in motion. A macro camera skims a black
// mirror of liquid in a studio: two coloured gels light the backdrop, a
// softbox hangs overhead and a string of out-of-focus lamps glows along the
// horizon, one spectrum band each. A drop falls through the frame before every
// beat and strikes on it: a crown splashes up, a Worthington jet climbs out of
// the crater, necks and throws a bead into the air, and the rings spread out
// across the surface, bending every reflection into bands of warm and cool.
// Every eight beats the rig changes its pattern: a single drop, twin drops
// whose rings interfere, or a line of drops walking across the frame. A small
// strobe behind the splash swells and fades on each beat, warm and cool in
// turn; it and the softbox are kept low enough that the rings bending their
// reflections never flicker the frame. The camera
// creeps forward on the shared 32-beat speed profile and banks gently; audio
// drives the light only, never the camera.
// param0 = Ring Width ; param1 = Expansion ; param2 = Persistence

const float RP_AHEAD = 2.6;   // how far ahead of the camera each drop lands
const float RP_RUNK = 0.20;   // world units per beat of travel at cruise

// Speed over the shared 32-beat profile, as osFlight, with the cycle's
// running distance read from a table instead of summed per pixel.
const float RP_RUN[33] = float[33](0.0, 1.0, 2.0, 3.0, 4.15, 5.6, 7.35, 9.4, 12.25, 15.75, 19.25, 22.75, 25.3, 26.325, 27.0, 27.95, 29.0, 30.15, 31.4, 32.75, 33.75, 34.35, 34.95, 35.55, 36.6, 38.475, 41.1, 44.475, 48.6, 53.1, 57.6, 61.05, 62.75);

// Beats' worth of travel at the start of beat m.
float rpBeatRun(float m) {
    return floor(m / 32.0) * RP_RUN[32] + RP_RUN[int(mod(m, 32.0))];
}

// x: beats' worth of travel now, y: current speed.
vec2 rpFlight(VisualUniforms u) {
    float n = floor(u.beatCount);
    float ph = saturate(u.beatPhase);
    float v0 = osBeatSpeed(n);
    float v1 = osBeatSpeed(n + 1.0);
    return vec2(rpBeatRun(n) + v0 * ph + 0.5 * (v1 - v0) * ph * ph, mix(v0, v1, ph));
}

float rpPathX(float z) { return 0.5 * sin(z * 0.23) + 0.25 * sin(z * 0.51 + 1.3); }

// The palette read once per pixel at its five stops and blended locally.
struct RpPalette { vec3 c0; vec3 c1; vec3 c2; vec3 c3; vec3 c4; };

RpPalette rpPalLoad(VisualUniforms u) {
    RpPalette P;
    P.c0 = palVisual(0.0, u);
    P.c1 = palVisual(0.26, u);
    P.c2 = palVisual(0.52, u);
    P.c3 = palVisual(0.78, u);
    P.c4 = palVisual(0.999, u);
    return P;
}

vec3 rpPal(RpPalette P, float t) {
    t = saturate(t) * 4.0;
    vec3 c = mix(P.c0, P.c1, smoothstep(0.0, 1.0, t));
    c = mix(c, P.c2, smoothstep(1.0, 2.0, t));
    c = mix(c, P.c3, smoothstep(2.0, 3.0, t));
    return mix(c, P.c4, smoothstep(3.0, 4.0, t));
}

// A gel colour: peak-normalised and pushed a little more saturated.
vec3 rpVivid(vec3 c, float s) {
    c = c / max(max(c.r, max(c.g, c.b)), 0.05);
    return max(mix(vec3(luma(c)), c, s), 0.0);
}

// The studio's lights, the same for the whole frame.
struct RpLight {
    vec3 warm; vec3 cool;   // the two gels
    vec3 soft;              // the overhead softbox
    vec3 acc;               // this beat's strobe colour
    float accA;             // its level
    float gel;              // gel level
    float gx;               // how far apart the gel pools sit
    vec3 b0; vec3 b1;       // six cached spectrum bands
};

float rpBand(RpLight L, float j) {
    float i = mod(j, 6.0);
    return i < 3.0 ? L.b0[int(i)] : L.b1[int(i - 3.0)];
}

// The studio seen along d (directions only: the backdrop is far away).
vec3 rpEnv(vec3 d, RpLight L) {
    float e = d.y;
    float ax = atan2_(d.x, max(d.z, 0.05));
    vec3 col = vec3(0.003, 0.003, 0.004) * smoothstep(-0.05, 0.2, e);
    // the two gel pools on the backdrop, kept apart so they never mix to grey
    vec2 gA = vec2(ax + L.gx, e - 0.2);
    vec2 gB = vec2(ax - L.gx, e - 0.2);
    col += L.warm * exp(-dot(gA * gA, vec2(16.0, 48.0))) * L.gel;
    col += L.cool * exp(-dot(gB * gB, vec2(16.0, 48.0))) * L.gel;
    // a string of out-of-focus lamps along the horizon, one band each
    float bx = (ax + 1.3) / 0.2;
    float bj = floor(bx);
    if (bj >= 0.0 && bj <= 12.0) {
        vec2 bq = vec2((fract(bx) - 0.5) * 0.2, e - 0.07 - 0.02 * sin(bj * 1.7));
        float br = length(bq);
        float disc = (1.0 - smoothstep(0.026, 0.031, br)) * (0.5 + 0.5 * smoothstep(0.01, 0.028, br));
        vec3 bc = mod(bj, 2.0) < 1.0 ? L.warm : L.cool;
        col += mix(bc, vec3(1.0), 0.25) * disc * (0.3 + 0.35 * rpBand(L, bj) + 0.25 * L.accA);
    }
    // the overhead softbox: two panels with a seam
    vec2 sb = vec2(ax / 0.42, (e - 0.74) / 0.24);
    float box = 1.0 - smoothstep(0.9, 1.0, max(abs(sb.x), abs(sb.y)));
    box *= 0.45 + 0.55 * smoothstep(0.02, 0.06, abs(sb.x));
    col += L.soft * box * 0.85;
    // two kicker strips at the sides, one per gel
    float ks = exp(-(abs(ax) - 1.12) * (abs(ax) - 1.12) * 500.0)
             * smoothstep(-0.02, 0.06, e) * (1.0 - smoothstep(0.35, 0.6, e));
    col += (ax < 0.0 ? L.warm : L.cool) * ks * 1.6;
    // the beat strobe low behind the splash
    vec2 st = vec2(ax, e - 0.1);
    col += L.acc * L.accA * (exp(-dot(st, st) * 300.0) * 0.5 + exp(-dot(st, st) * 20.0) * 0.03);
    return col;
}

// Which of the three patterns the rig drops in the eight-beat block holding
// beat m, never the same twice running.
float rpForm(float m) {
    float k = floor(m / 8.0);
    float a = floor(hash11(k * 1.37 + 0.21) * 2.999);
    float b = floor(hash11((k - 1.0) * 1.37 + 0.21) * 2.999);
    return a == b ? mod(a + 1.0, 3.0) : a;
}

// Where drop j of beat m lands (xz), and its size scale (w).
vec3 rpDrop(float m, float j) {
    float z = rpBeatRun(m) * RP_RUNK + RP_AHEAD;
    float f = rpForm(m);
    float h = hash11(mod(m, 251.0) * 0.618 + j * 0.31);
    float x = f < 0.5 ? (h - 0.5) * 0.3
            : f < 1.5 ? (j * 2.0 - 1.0) * 0.4 + (h - 0.5) * 0.08
            : (mod(m, 8.0) - 3.5) * 0.17;
    float sc = f > 0.5 && f < 1.5 ? 0.72 : 0.9 + 0.25 * h;
    return vec3(rpPathX(z) + x, z + (h - 0.5) * 0.3, sc);
}

float rpDrops(float m) { return abs(rpForm(m) - 1.0) < 0.5 ? 2.0 : 1.0; }

// One splash at c, a beats after impact: crown, jet and the bead it throws.
float rpSplash(vec3 p, vec3 c, float a) {
    vec3 q = vec3(p.x - c.x, p.y, p.z - c.y);
    float sc = c.z;
    float rq = length(q.xz);
    float d = 1e3;
    if (a < 0.3) {
        // the crown: a thin flared sheet with a scalloped rim
        float tc = a / 0.3;
        float rc = (0.08 + 0.3 * tc) * sc + 0.45 * max(q.y, 0.0);
        float hc = 0.15 * sc * sin(3.14159 * tc);
        float rim = hc * (0.72 + 0.28 * cos(atan2_(q.z, q.x) * 13.0));
        d = max(abs(rq - rc) - 0.011 * (1.0 - 0.5 * tc), max(q.y - rim, -q.y - 0.02));
    }
    if (a > 0.17 && a < 0.62) {
        // droplets flung from the crown's points, one per scallop
        const float SECTOR = 0.48332194;   // 2 pi / 13
        float la = mod(atan2_(q.z, q.x) + 0.5 * SECTOR, SECTOR) - 0.5 * SECTOR;
        float ts = a - 0.17;
        vec3 dq = vec3(rq * cos(la) - (0.23 * sc + 0.55 * ts), q.y - (0.14 * sc + 0.7 * ts - 3.0 * ts * ts), rq * sin(la));
        d = min(d, length(dq) - 0.011 * sc);
    }
    float tj = (a - 0.1) / 1.0;
    if (tj > 0.0 && tj < 1.0) {
        // the Worthington jet: a tapering column that necks and pinches off
        float hj = 0.6 * sc * pow(sin(3.14159 * tj), 0.75);
        float sep = smoothstep(0.34, 0.4, a);
        float y = clamp(q.y, 0.0, hj);
        float rad = (0.028 + 0.1 * exp(-y * 8.0)) * sc * (1.0 - 0.35 * tj);
        float neck = exp(-(y - hj + 0.06) * (y - hj + 0.06) * 600.0);
        rad *= 1.0 - 0.6 * neck * smoothstep(0.2, 0.34, a) * (1.0 - sep);
        float jet = max(rq - rad, q.y - hj);
        jet = min(jet, length(vec3(q.x, q.y - hj, q.z)) - mix(0.045, 0.026, sep) * sc);
        d = min(d, jet);
    }
    float tb = a - 0.37;
    if (tb > 0.0) {
        // the bead, thrown clear and falling back
        float h0 = 0.6 * sc * pow(sin(3.14159 * 0.27), 0.75);
        float yb = h0 + 0.06 + 0.9 * tb - 2.1 * tb * tb;
        if (yb > -0.05) d = min(d, length(vec3(q.x, (q.y - yb) * 0.9, q.z)) - 0.04 * sc);
    }
    return d;
}

// Everything in the air: the falling drops, the newest splashes, the last ones.
struct RpAir {
    vec3 f0; vec3 f1; float nf;   // drops falling toward the next beat
    vec3 a0; vec3 a1; float na;   // this beat's splashes
    vec3 o0; vec3 o1; float no;   // the last beat's
    float ph;
};

float rpMap(vec3 p, RpAir A) {
    float yf = 0.065 + 2.6 * (1.0 - A.ph * A.ph);
    float d = length(vec3(p.x - A.f0.x, (p.y - yf) * 0.8, p.z - A.f0.y)) - 0.06 * A.f0.z;
    if (A.nf > 1.5) d = min(d, length(vec3(p.x - A.f1.x, (p.y - yf) * 0.8, p.z - A.f1.y)) - 0.06 * A.f1.z);
    d = min(d, rpSplash(p, A.a0, A.ph));
    if (A.na > 1.5) d = min(d, rpSplash(p, A.a1, A.ph));
    d = min(d, rpSplash(p, A.o0, 1.0 + A.ph));
    if (A.no > 1.5) d = min(d, rpSplash(p, A.o1, 1.0 + A.ph));
    return d;
}

// The ray's span through the vertical column around c, as (enter, exit).
vec2 rpColumn(vec3 ro, vec3 rd, vec2 c, float r, vec2 span) {
    vec2 oc = ro.xz - c;
    float a = max(dot(rd.xz, rd.xz), 1e-5);
    float b = dot(oc, rd.xz);
    float h = b * b - a * (dot(oc, oc) - r * r);
    if (h < 0.0) return span;
    h = sqrt(h);
    vec2 t = vec2(-b - h, -b + h) / a;
    // clip to the height of the action
    float y0 = ro.y + rd.y * t.x, y1 = ro.y + rd.y * t.y;
    if (max(y0, y1) < -0.02 || min(y0, y1) > 2.8) return span;
    return vec2(min(span.x, max(t.x, 0.0)), max(span.y, t.y));
}

vec2 rpBounds(vec3 ro, vec3 rd, RpAir A) {
    vec2 s = vec2(1e4, -1.0);
    s = rpColumn(ro, rd, A.f0.xy, 0.1, s);
    s = rpColumn(ro, rd, A.a0.xy, 0.6, s);
    s = rpColumn(ro, rd, A.o0.xy, 0.25, s);
    if (A.nf > 1.5) s = rpColumn(ro, rd, A.f1.xy, 0.1, s);
    if (A.na > 1.5) s = rpColumn(ro, rd, A.a1.xy, 0.6, s);
    if (A.no > 1.5) s = rpColumn(ro, rd, A.o1.xy, 0.25, s);
    return s;
}

// March the liquid in the air between t0 and t1; returns the hit distance or -1.
float rpMarch(vec3 ro, vec3 rd, vec2 span, RpAir A, int steps) {
    float t = span.x;
    for (int i = 0; i < 64; i++) {
        if (i >= steps) break;
        float d = rpMap(ro + rd * t, A);
        if (d < 0.0006 * t + 0.0003) return t;
        t += d * 0.85;
        if (t > span.y) break;
    }
    return -1.0;
}

vec3 rpNormal(vec3 p, RpAir A) {
    const vec2 k = vec2(1.0, -1.0);
    const float h = 0.0015;
    return normalize(k.xyy * rpMap(p + k.xyy * h, A) + k.yyx * rpMap(p + k.yyx * h, A)
                   + k.yxy * rpMap(p + k.yxy * h, A) + k.xxx * rpMap(p + k.xxx * h, A));
}

// What a direction below the horizon sees: the black mirror, roughly.
vec3 rpEnvAny(vec3 d, RpLight L) {
    return d.y >= 0.0 ? rpEnv(d, L) : rpEnv(vec3(d.x, -d.y, d.z), L) * 0.45;
}

// A body of clear liquid: the studio mirrored in it, and seen through it
// upside down, as a drop is a lens.
vec3 rpLiquid(vec3 rd, vec3 n, RpLight L) {
    float cosi = saturate(-dot(rd, n));
    float fr = 0.03 + 0.97 * pow(1.0 - cosi, 5.0);
    vec3 c1 = rpEnvAny(reflect(rd, n), L);
    vec3 ex = normalize(rd - 1.5 * (n - rd * dot(n, rd)));
    vec3 c2 = rpEnvAny(ex, L);
    // the gels rim the liquid from either side, the strobe from behind
    float rim = pow(1.0 - cosi, 3.0);
    vec3 side = n.x < 0.0 ? L.warm : L.cool;
    return c1 * fr + c2 * (1.0 - fr) * 0.85 + side * rim * L.gel * 1.2 + L.acc * L.accA * rim * 0.8;
}

// Lens falloff and a touch of interleaved-gradient dither.
vec3 rpFinish(vec3 col, vec2 p, vec2 uv, VisualUniforms u) {
    col *= 1.0 - 0.25 * smoothstep(0.9, 2.0, length(p));
    float ign = fract(52.9829189 * fract(dot(uv * u.resolution, vec2(0.06711056, 0.00583715))));
    col += (ign - 0.5) * 0.0015;
    return max(col, 0.0); // LINEAR HDR — post chain tonemaps
}

vec3 osBody(vec2 uv, VisualUniforms u) {
    vec2 p = centered(uv, u.resolution);
    p.y = -p.y;
    float detail = osDetail(u);
    float tw = mod(u.time, 600.0);
    RpPalette P = rpPalLoad(u);

    float ringW = mix(0.6, 1.6, u.param0);        // packet width scale
    float expansion = mix(0.3, 0.85, u.param1);   // ring speed, units per beat
    float persist = mix(0.75, 0.3, u.param2);     // decay per beat

    float n = floor(u.beatCount);
    float ph = saturate(u.beatPhase);

    // ---- the lights ----
    float chorus = step(2.0, mod(floor(u.beatCount / 16.0), 4.0));
    RpLight L;
    float cBeat = osCalmBeat(u);
    vec3 warm0 = rpVivid(rpPal(P, mix(0.93, 0.99, chorus)) * vec3(1.0, 0.62, 0.34), 1.6);
    vec3 cool0 = rpVivid(rpPal(P, mix(0.48, 0.4, chorus)) * vec3(0.7, 0.9, 1.0), 1.3);
    L.warm = mix(warm0, atLuma(cool0, max(luma(warm0), 1e-4)), 0.35 * cBeat);
    L.cool = mix(cool0, atLuma(warm0, max(luma(cool0), 1e-4)), 0.35 * cBeat);
    L.soft = mix(vec3(1.0, 0.97, 0.92), L.warm, 0.1);
    L.acc = mod(n, 2.0) < 1.0 ? L.warm : L.cool;
    L.accA = exp(-ph * 4.0) * (0.2 + 0.65 * cBeat);
    L.gx = 0.48 + 0.12 * sin(tw * 0.11);
    L.gel = 0.15 + 0.10 * u.level + 0.06 * u.treble;
    vec3 lv3 = vec3(saturate(u.level));
    L.b0 = mix(lv3, vec3(bandAt(u, 0.04), bandAt(u, 0.16), bandAt(u, 0.3)), 0.25);
    L.b1 = mix(lv3, vec3(bandAt(u, 0.46), bandAt(u, 0.62), bandAt(u, 0.8)), 0.25);

    // ---- camera: creeps forward on the speed profile ----
    vec2 fl = rpFlight(u);
    float zc = fl.x * RP_RUNK;
    float rush = saturate((fl.y - 1.0) / 2.5);
    // a breakdown dims the gels to the lamps alone; a burst opens them up
    L.gel *= mix(0.85, 1.1, smoothstep(0.5, 3.0, fl.y));
    vec3 ro = vec3(rpPathX(zc) + 0.2 * sin(tw * 0.05), 0.42 + 0.06 * sin(tw * 0.07), zc);
    float zt = zc + RP_AHEAD;
    vec3 ta = vec3(rpPathX(zt) + 0.1 * sin(tw * 0.031), 0.2 + 0.05 * sin(tw * 0.043), zt);
    float fov = 2.26 - 0.05 * rush;
    vec3 rd = osCamera(ro, ta, osBank(u, 0.04), fov, p);
    float pa = 2.0 / (u.resolution.y * fov);

    // ---- the drops in the air ----
    RpAir A;
    A.ph = ph;
    A.f0 = rpDrop(n + 1.0, 0.0); A.f1 = rpDrop(n + 1.0, 1.0); A.nf = rpDrops(n + 1.0);
    A.a0 = rpDrop(n, 0.0);       A.a1 = rpDrop(n, 1.0);       A.na = rpDrops(n);
    A.o0 = rpDrop(n - 1.0, 0.0); A.o1 = rpDrop(n - 1.0, 1.0); A.no = rpDrops(n - 1.0);
    int airSteps = osSteps(20.0, 56.0, detail);

    float tS = rd.y < -1e-4 ? -ro.y / rd.y : 1e4;
    vec2 span = rpBounds(ro, rd, A);
    span.y = min(span.y, tS);
    float tA = span.y > span.x ? rpMarch(ro, rd, span, A, airSteps) : -1.0;
    if (tA > 0.0) {
        vec3 hp = ro + rd * tA;
        return rpFinish(rpLiquid(rd, rpNormal(hp, A), L), p, uv, u);
    }
    if (rd.y > -1e-4) return rpFinish(rpEnv(rd, L), p, uv, u);

    // ---- the liquid surface: rings from the last few drops, a faint swell ----
    vec3 sp = ro + rd * tS;
    float pfw = tS * pa / max(-rd.y, 0.04);
    vec2 grad = vec2(0.0);
    vec3 glow = vec3(0.0);
    float kf = 56.0;
    float aaR = exp(-kf * kf * pfw * pfw * 0.6);
    int nSlots = osSteps(4.0, 7.0, detail);
    for (int k = 0; k < 7; k++) {
        if (k >= nSlots) break;
        float m = n - float(k);
        float age = float(k) + ph;
        float nd = rpDrops(m);
        for (int j = 0; j < 2; j++) {
            if (float(j) >= nd) break;
            vec3 c = rpDrop(m, float(j));
            vec2 dv = sp.xz - c.xy;
            float r = length(dv);
            vec2 dir = dv / max(r, 1e-4);
            // the crater the drop punches, closing as the jet climbs
            float sg = (0.07 + 0.25 * age) * c.z;
            float cd = 0.035 * c.z * sin(3.14159 * saturate(age / 0.45)) * step(age, 0.45);
            grad += dir * cd * 2.0 * r / (sg * sg) * exp(-r * r / (sg * sg));
            // the ring packet, ringing longer behind its front
            float R = 0.1 * c.z + age * expansion;
            float s = r - R;
            float w = (0.05 + 0.035 * age) * ringW;
            float wb = s < 0.0 ? w * 2.4 : w;
            if (abs(s) < wb * 3.5) {
                float env = exp(-s * s / (wb * wb));
                float amp = 0.0065 * c.z * exp(-age * persist) / (1.0 + 1.5 * r) * smoothstep(0.0, 0.1, age) * (1.0 + 0.55 * cBeat);
                float cs = cos(kf * s), sn = sin(kf * s);
                float dh = amp * (-2.0 * s / (wb * wb) * cs * exp(-pfw * pfw / (wb * wb)) - kf * sn * aaR) * env;
                grad += dh * dir;
            }
            // the strobe flash glows through the water at the impact
            glow += L.acc * exp(-r * r * 22.0) * exp(-age * 4.5) * 0.5 * L.accA;
        }
    }
    float swell = 0.0014 + 0.0011 * u.level + 0.0012 * u.bass;

    int nSwell = osSteps(2.0, 3.0, detail);
    for (int i = 0; i < 3; i++) {
        if (i >= nSwell) break;
        float fi = float(i);
        float ang = fi * 2.1 + 0.4;
        vec2 dir = vec2(cos(ang), sin(ang));
        float fk = 6.0 + 4.0 * fi;
        float ph2 = dot(sp.xz, dir) * fk + tw * (1.1 + 0.3 * fi);
        float aaS = exp(-fk * fk * pfw * pfw * 0.6);
        grad += dir * swell / (1.0 + fi) * fk * cos(ph2) * aaS * 0.3;
    }
    vec3 nrm = normalize(vec3(-grad.x, 1.0, -grad.y));
    float cosi = saturate(-dot(rd, nrm));
    float fres = 0.02 + 0.98 * pow(1.0 - cosi, 5.0);
    vec3 rr = reflect(rd, nrm);
    rr.y = abs(rr.y);
    vec3 refl = rpEnv(rr, L);
    // the splashes stand in the mirror too
    if (detail > 0.0) {
        vec3 sp2 = sp + nrm * 0.002;
        vec2 span2 = rpBounds(sp2, rr, A);
        if (span2.y > span2.x) {
            float t2 = rpMarch(sp2, rr, span2, A, osSteps(0.0, 40.0, detail));
            if (t2 > 0.0) refl = rpLiquid(rr, rpNormal(sp2 + rr * t2, A), L);
        }
    }
    // dark dyed liquid below the surface, faintly lit by the gels
    vec3 under = (L.warm + L.cool) * 0.004 + glow;
    vec3 col = refl * fres * 1.4 + under * (1.0 - fres);
    return rpFinish(col, p, uv, u);
}

// Reds stay off saturated red through the vivid present (common.glsl).
vec3 visual(vec2 uv, VisualUniforms u) { return osOffRed(osBody(uv, u)); }

in vec2 vUV;
layout(location=0) out vec4 fragColor;
void main() {
    fragColor = vec4(suppressGreenCast(visual(vUV, u)), 1.0);
}
