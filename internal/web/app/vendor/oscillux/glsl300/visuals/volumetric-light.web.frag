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
// Volumetric light.
// A slow dolly down a dark, hazy hall. Low warm sunlight pours through a row
// of tall leaded windows along one wall, while cold light from round
// clerestory windows high on the other wall falls steeply the other way, so
// warm and cold shafts cross in the middle of the nave. The haze turns every
// pane into a solid shaft, broken by the shadows of two rows of fluted
// pillars and by clouds drifting past outside; the deep haze down the nave
// glows with the light it has gathered. Dust hangs in the air and only shows
// where it crosses a shaft. The polished stone floor catches the pools of
// light and mirrors the windows. Calm under loud music: each window brightens
// a little with the smoothed level plus its own band, a faint swell rolls
// down the row on the beat, the clerestory warms with the level, clouds drift
// slowly past and the dust glints softly. Beats never jump the light of the
// whole hall. The camera dollies slowly and steadily with no beat surges,
// never following the audio. Reds stay just off saturated red. The shafts are prefiltered by the march step, so they stay smooth
// instead of grainy at every detail level.
// param0 = Haze ; param1 = Beam Count (panes per window) ; param2 = Dust

const float VL_HW = 5.0;     // half width of the hall (walls at x = -+5)
const float VL_SP = 4.0;     // pillar and window spacing along the hall
const float VL_PX = 3.0;     // pillar rows at x = -+3
const float VL_PR = 0.36;    // pillar radius
const float VL_CEIL = 9.0;
const float VL_OY = 7.35;    // clerestory oculus centre height
const float VL_OR = 0.8;    // oculus radius

struct VLLight {
    vec3 sun;     // clear-glass sunlight
    vec3 paneA;   // three stained-glass colours
    vec3 paneB;
    vec3 paneC;
    vec3 cool;    // clerestory light
    vec4 eA;      // spectrum energy for windows 0..3 and 4..7 of each run of eight
    vec4 eB;
    vec3 L;       // direction the sunlight travels (+x)
    vec3 L2;      // direction the clerestory light travels (-x)
    float cols;
    float tw;
    float wave;
    float bass;
    float flare;  // clerestory beat flare
    float pen;    // penumbra growth per unit travelled
    vec3 avgT;    // mean glass tint, for shafts blurred past the pane size
};

// Keeps every red just off saturated red once tonemapped: green (for warm
// reds) or blue (for pink ones) rises to at least 0.3 of red, so no red area
// can strobe, while the hue barely moves.
float vlTone(float x) { return x * (2.51 * x + 0.03) / (x * (2.43 * x + 0.59) + 0.14); }
float vlToneInv(float y) {
    y = clamp(y, 0.0, 0.999);
    float a = 2.51 - 2.43 * y, b = 0.03 - 0.59 * y;
    return (-b + sqrt(b * b + 0.56 * a * y)) / (2.0 * a);
}
vec3 vlOffRed(vec3 c) {
    float r = vlTone(c.r), g = vlTone(c.g), b = vlTone(c.b);
    float need = 0.3 * r - g - b;
    if (need <= 0.0) return c;
    if (c.g > c.b) c.g = max(c.g, vlToneInv(g + need));
    else c.b = max(c.b, vlToneInv(b + need));
    return c;
}

// Interleaved gradient noise: a well spread per-pixel offset, so the march
// jitter reads as a fine, even dither instead of white grain.
float vlIGN(vec2 px) { return fract(52.9829189 * fract(dot(px, vec2(0.06711056, 0.00583715)))); }

// Tint of one pane: clear glass with deep stained panes in three colours;
// the tracery head of every window is stained.
vec3 vlPane(vec2 pid, float top, VLLight lt) {
    float hp = hash21(pid * vec2(1.31, 2.17) + 0.7);
    float hs = fract(hp * 7.13);
    vec3 st = hs < 0.4 ? lt.paneA : (hs < 0.75 ? lt.paneB : lt.paneC);
    return step(0.5, hp) + top > 0.5 ? st * (1.2 + 0.5 * hs) : lt.sun * (0.75 + 0.4 * hp);
}

// The cloud cover, band level and travelling beat agree between the
// visible window, its reflection and its shaft of scattered light.
float vlWindowLight(vec2 q, float k, VLLight lt) {
    float cx0 = q.x * 0.09 - lt.tw * 0.2;
    float cl = sin(cx0) * sin(cx0 * 0.61 + q.y * 0.11 + 1.3) + 0.4 * sin(cx0 * 1.7 - q.y * 0.07 + 0.4);
    cl = 0.15 + 0.85 * smoothstep(-0.75, 0.25, cl);
    float k8 = mod(k, 8.0);
    vec4 sel = step(abs(vec4(k8) - vec4(0.0, 1.0, 2.0, 3.0)), vec4(0.5));
    vec4 selB = step(abs(vec4(k8) - vec4(4.0, 5.0, 6.0, 7.0)), vec4(0.5));
    float e = dot(lt.eA, sel) + dot(lt.eB, selB);
    float sw = exp(-abs(k * VL_SP - lt.wave) * 0.15);
    return cl * (0.8 + 0.15 * e + 0.12 * sw * lt.bass);
}

// Window glass seen at q = (z, y) on the left wall: tint times light, zero
// on stone and lead. pen widens the edges: the sun's penumbra plus the
// march's own footprint, so the shafts are filtered rather than sampled.
vec3 vlWindow(vec2 q, float pen, VLLight lt) {
    float k = floor(q.x / VL_SP);
    float lz = q.x - (k + 0.5) * VL_SP;
    float hw = 0.66;
    float y0 = 1.8, y1 = 6.1;
    float ar = length(vec2(lz, max(q.y - y1, 0.0)));
    float inside = (1.0 - smoothstep(hw - 0.03 - pen, hw + pen, ar)) * smoothstep(y0 - pen, y0 + 0.03 + pen, q.y);
    if (inside <= 0.0) return vec3(0.0);
    // lead: vertical bars between panes, horizontal bars every 0.72
    float cw = 2.0 * hw / lt.cols;
    float cx = (lz + hw) / cw;
    float ry = (q.y - y0) / 0.72;
    float dv = abs(fract(cx) - 0.5) * cw;
    float dh = abs(fract(ry) - 0.5) * 0.72;
    float lead = smoothstep(0.0, 1.0, (0.5 * cw - dv) / (0.05 + pen)) * smoothstep(0.0, 1.0, (0.36 - dh) / (0.04 + pen));
    lead = mix(lead, 0.7, saturate(pen * 6.0 - 0.3));
    vec2 pid = vec2(mod(k, 61.0) * 7.0 + floor(cx), floor(ry));
    float top = step(y1 - 0.2, q.y);
    vec3 tint = vlPane(pid, top, lt);
    // a blurred sample straddles the panes beside it: blend in the nearer
    // neighbour in each direction, so the mosaic is filtered, not sampled
    vec2 fq = vec2(fract(cx), fract(ry));
    vec2 bw = vec2(pen / cw, pen / 0.72);
    if (bw.x + bw.y > 0.06 && pen < 3.0) {
        vec2 dn = vec2(fq.x < 0.5 ? -1.0 : 1.0, fq.y < 0.5 ? -1.0 : 1.0);
        vec2 eb = min(fq, 1.0 - fq);
        vec2 wb = 0.5 * (1.0 - smoothstep(vec2(0.0), max(bw, vec2(1e-3)), eb));
        vec3 tx = vlPane(pid + vec2(dn.x, 0.0), top, lt);
        vec3 ty = vlPane(pid + vec2(0.0, dn.y), top, lt);
        vec3 txy = vlPane(pid + dn, top, lt);
        tint = mix(mix(tint, tx, wb.x), mix(ty, txy, wb.x), wb.y);
    }
    // hand-made glass is thicker at the edges of each pane: brighter centres
    vec2 pc = fq - 0.5;
    tint *= mix(1.25 - 1.3 * dot(pc, pc), 1.03, saturate(2.0 * (bw.x + bw.y)));
    // once the blur spans whole panes, use their mean so the pane mosaic
    // never aliases into grain inside a wide, far shaft
    tint = mix(tint, lt.avgT, saturate(pen * 0.7 - 1.1));
    // clouds drifting past outside
    return tint * (inside * lead * vlWindowLight(q, k, lt));
}

// Round clerestory window on the right wall at q = (z, y): a rose of eight
// petals in cold glass with a warm centre.
vec3 vlOculus(vec2 q, float pen, VLLight lt) {
    float k = floor(q.x / VL_SP + 0.5);
    vec2 o = vec2(q.x - k * VL_SP, q.y - VL_OY);
    float r = length(o);
    float inside = 1.0 - smoothstep(VL_OR - 0.04 - pen, VL_OR + pen, r);
    if (inside <= 0.0) return vec3(0.0);
    float a = atan2_(o.y, o.x + 1e-5);
    float spoke = abs(fract(a * 1.2732395 + 0.5) - 0.5) * r * 0.785;   // 8 spokes
    float ring = abs(r - 0.42);
    float tr = smoothstep(0.0, 1.0, (spoke - 0.025) / (0.035 + pen)) * smoothstep(0.0, 1.0, (ring - 0.02) / (0.03 + pen));
    tr = max(tr, 1.0 - smoothstep(0.17, 0.2 + pen, r));
    tr = mix(tr, 0.75, saturate(pen * 5.0 - 0.3));
    vec3 c = r < 0.42 ? mix(lt.paneC, lt.cool, 0.5) : lt.cool;
    float pet = fract(floor(a * 1.2732395 + 0.5) * 0.37 + k * 0.21);
    c = mix(c, lt.paneB, step(0.72, pet) * step(0.42, r));
    return c * (inside * tr * (0.4 + 0.9 * lt.flare));
}

// Pillar shadow on the way from the window to p for light travelling along
// L: 1 lit, 0 shadowed. blur widens the shadow edge.
float vlPillarRow(vec3 p, vec3 L, float xr, float blur) {
    float s = (p.x - xr) / L.x;
    if (s <= 0.0) return 1.0;
    float z = p.z - L.z * s;
    float dz = z - (floor(z / VL_SP + 0.5)) * VL_SP;
    float perp = abs(dz) * abs(L.x) * inversesqrt(L.x * L.x + L.z * L.z);
    return smoothstep(VL_PR - 0.02 - blur, VL_PR + 0.06 + blur, perp);
}

// Sunlight arriving at p through the left windows and past the pillars.
vec3 vlSunA(vec3 p, float blur, VLLight lt) {
    float s = (p.x + VL_HW) / lt.L.x;
    vec3 q = p - lt.L * s;
    vec3 c = vlWindow(q.zy, lt.pen * s + blur, lt);
    if (c.r + c.g + c.b <= 0.0) return c;
    return c * (vlPillarRow(p, lt.L, -VL_PX, blur) * vlPillarRow(p, lt.L, VL_PX, blur));
}

// Cold light arriving at p through the clerestory oculi on the right wall.
vec3 vlSunB(vec3 p, float blur, VLLight lt) {
    float s = (p.x - VL_HW) / lt.L2.x;
    vec3 q = p - lt.L2 * s;
    vec3 c = vlOculus(q.zy, lt.pen * 1.5 * s + blur, lt);
    if (c.r + c.g + c.b <= 0.0) return c;
    return c * (vlPillarRow(p, lt.L2, VL_PX, blur) * vlPillarRow(p, lt.L2, -VL_PX, blur));
}

// Project the broad shaft footprint separately from the sharply resolved
// windows, dust and surface shadows. Integrate tracery below the footprint.
vec3 vlShaft(vec3 p, float blur, VLLight lt) {
    float s = (p.x + VL_HW) / lt.L.x;
    vec2 q = p.zy - lt.L.zy * s;
    float pen = lt.pen * s + blur;
    float k = floor(q.x / VL_SP);
    float x = q.x - (k + 0.5) * VL_SP;
    float ar = length(vec2(x, max(q.y - 6.1, 0.0)));
    float win = (1.0 - smoothstep(0.63 - pen, 0.66 + pen, ar))
              * smoothstep(1.8 - pen, 1.83 + pen, q.y);
    if (win <= 0.0) return vec3(0.0);
    float cx = (x + 0.66) * (lt.cols / 1.32);
    vec2 pid = vec2(mod(k, 61.0) * 7.0 + floor(cx), floor((q.y - 1.8) / 0.72));
    vec3 tint = mix(vlPane(pid, step(5.9, q.y), lt), lt.avgT, smoothstep(0.1, 1.8, pen));
    float shadow = vlPillarRow(p, lt.L, -VL_PX, blur) * vlPillarRow(p, lt.L, VL_PX, blur);
    return tint * (win * vlWindowLight(q, k, lt) * shadow * 0.72);
}

// Smoke density: two noise lookups, sheared with height so it reads as 3D.
float vlHaze(vec3 p, float tw) {
    float a = vnoise(p.xz * vec2(0.7, 0.45) + vec2(tw * 0.07, -tw * 0.12));
    float b = vnoise(p.zy * vec2(0.5, 0.8) + vec2(-tw * 0.09, tw * 0.05) + 5.0);
    float s = a * b;
    return (0.25 + 3.0 * s * s) * exp(-p.y * 0.05);
}

// Front-most pillar the pixel touches, either row, and how much of the pixel
// it covers: 1 inside, falling to 0 across one pixel at the silhouette, so
// the edges are antialiased. skip leaves out one pillar (to find what lies
// behind a silhouette). 1e4 if none.
float vlPillars(vec3 ro, vec3 rd, float tmax, float pix, vec2 skip, out vec2 nrm, out vec2 cen, out float cov) {
    float best = tmax;
    nrm = vec2(0.0);
    cen = vec2(1e4);
    cov = 0.0;
    float k0 = floor(ro.z / VL_SP) - 1.0;
    float a = dot(rd.xz, rd.xz);
    if (a < 1e-6) return 1e4;
    float ia = 1.0 / a;
    for (int i = 0; i < 14; i++) {
        float cz = (k0 + float(i)) * VL_SP;
        if (rd.z > 0.0 && cz > ro.z + best * rd.z + 1.0) break;
        // From inside the nave only the row ahead of the ray can be hit.
        vec2 c0 = vec2(rd.x < 0.0 ? -VL_PX : VL_PX, cz);
        if (abs(c0.x - skip.x) + abs(c0.y - skip.y) < 0.01) continue;
        vec2 o = ro.xz - c0;
        float b = dot(o, rd.xz);
        float tc = -b * ia;                       // closest approach
        if (tc <= 0.0 || tc > best + VL_PR) continue;
        float oo = dot(o, o);
        float dd = sqrt(max(oo - b * b * ia, 0.0));
        float cv = saturate(0.5 + (VL_PR - dd) / max(tc * pix, 1e-4));
        if (cv <= 0.0) continue;
        float disc = b * b - a * (oo - VL_PR * VL_PR);
        float t = disc > 0.0 ? (-b - sqrt(disc)) * ia : tc;
        if (t > 0.0 && t < best) {
            best = t;
            cen = c0;
            cov = cv;
            vec2 e = o + rd.xz * t;
            nrm = e / max(length(e), 1e-4);
        }
    }
    return best < tmax ? best : 1e4;
}

// Fluted stone pillar at hp (normal pn), sunlit where a shaft lands, rim lit
// by the glow.
vec3 vlPillarCol(vec3 hp, vec2 pn, vec3 rd, VLLight lt, vec3 amb) {
    vec3 L = lt.L;
    float ang = atan2_(pn.y, pn.x);
    float fl16 = sin(ang * 18.0);
    vec3 n = normalize(vec3(pn.x, 0.0, pn.y) + 0.18 * fl16 * vec3(-pn.y, 0.0, pn.x));
    vec3 s = vlSunA(hp + n * 0.03, 0.0, lt);
    vec3 s2 = vlSunB(hp + n * 0.03, 0.0, lt);
    float dif = saturate(dot(n, -L));
    float dif2 = saturate(dot(n, -lt.L2));
    float rim = pow(1.0 - saturate(dot(n, -rd)), 3.0);
    float ao = 0.6 + 0.4 * fl16 * fl16;
    // a carved band near the base and the capital
    float mold = exp(-sq((hp.y - 0.45) * 9.0)) + exp(-sq((hp.y - 6.6) * 7.0));
    // the haze's glow bounces softly onto the side facing the windows
    float bounce = 0.5 + 0.5 * dot(n, vec3(-1.0, 0.0, 0.0));
    return (s * dif * 0.4 + s2 * dif2 * 0.45) * ao + amb * (2.0 + 2.0 * mold) +
          lt.sun * 0.006 * bounce * ao +
          (lt.sun * 0.015 + lt.cool * 0.012) * rim;
}

// Surface colour at distance tHit: a pillar (normal pn) or the floor,
// walls or vault, whichever plane tHit matches.
vec3 vlShade(vec3 ro, vec3 rd, float tHit, bool isPillar, vec2 pn, vec4 tPl, float pix,
             VLLight lt, vec3 amb, float tw) {
    vec3 L = lt.L;
    float tF = tPl.x, tC = tPl.y, tL = tPl.z, tR = tPl.w;
    vec3 col = vec3(0.0);
    vec3 hp = ro + rd * tHit;
    float gw = max(0.004, tHit * pix);
    if (isPillar) {
        col = vlPillarCol(hp, pn, rd, lt, amb);
    } else if (tHit == tF) {
        // polished stone floor: marble tiles, light pools and a soft mirror of the windows
        vec2 cell = floor(hp.xz * 0.5);
        float chk = mod(cell.x + cell.y, 2.0);
        float tile = 0.55 + 0.25 * chk + 0.2 * hash21(mod(cell, 97.0));
        vec2 gl = abs(fract(hp.xz * 0.5) - 0.5);
        float grout = smoothstep(0.0, 0.03 + gw, 0.5 - max(gl.x, gl.y));
        float vein = smoothstep(0.55, 0.75, fbm(hp.xz * 0.9 + 3.0));
        tile *= grout * (0.85 + 0.3 * vein);
        vec3 s = vlSunA(hp, 0.0, lt) + vlSunB(hp, 0.0, lt);
        col = s * (0.13 * tile) + amb * tile;
        vec3 rr = vec3(rd.x, -rd.y, rd.z);
        float rough = 0.35 + 0.65 * vnoise(hp.xz * 1.7);
        float fres = 0.04 + 0.96 * pow(1.0 - saturate(-rd.y), 5.0);
        if (rr.x < -1e-3) {
            float tw2 = (-VL_HW - hp.x) / rr.x;
            vec3 wp = hp + rr * tw2;
            vec3 g = vlWindow(wp.zy + vec2(0.0, 0.18 * rough), 0.12, lt);
            col += g * 2.0 * fres * rough * grout * exp(-tw2 * 0.06);
        } else if (rr.x > 1e-3) {
            float tw2 = (VL_HW - hp.x) / rr.x;
            vec3 wp = hp + rr * tw2;
            vec3 g = vlOculus(wp.zy + vec2(0.0, 0.2 * rough), 0.12, lt);
            col += g * 2.0 * fres * rough * grout * exp(-tw2 * 0.06);
        }
    } else if (tHit == tL) {
        // window wall: glowing glass, the sun glaring through clear panes,
        // stone around the frames lit by the glass's own glow
        vec3 g = vlWindow(hp.zy, gw, lt);
        float stone = 0.6 + 0.4 * vnoise(hp.zy * vec2(2.0, 3.0));
        float rip = 0.6 + 0.8 * vnoise(hp.zy * vec2(5.0, 3.0) + vec2(0.0, tw * 0.02));
        rip *= 0.85 + 0.3 * vnoise(hp.zy * vec2(23.0, 17.0));
        float glare = pow(saturate(-dot(rd, L)), 12.0);
        float lz = hp.z - (floor(hp.z / VL_SP) + 0.5) * VL_SP;
        float halo = exp(-max(abs(lz) - 0.66, 0.0) * 3.0) * smoothstep(1.2, 2.2, hp.y) * (1.0 - smoothstep(5.8, 7.4, hp.y));
        col = g * (1.5 * rip + 6.0 * glare) + amb * stone * 1.5 + lt.sun * halo * stone * 0.02;
    } else if (tHit == tR) {
        // far wall: the oculi glowing cold, shaded windows below, and the
        // warm shafts where they land
        vec3 s = vlSunA(hp, 0.0, lt);
        float stone = 0.7 + 0.3 * vnoise(hp.zy * vec2(1.5, 2.5));
        vec3 g = vlWindow(vec2(hp.z + 1.3, hp.y), gw, lt);
        float rip = 0.5 + 0.8 * vnoise(hp.zy * vec2(4.0, 2.6));
        vec3 oc = vlOculus(hp.zy, gw, lt);
        float glare2 = pow(saturate(-dot(rd, lt.L2)), 10.0);
        float oz = hp.z - floor(hp.z / VL_SP + 0.5) * VL_SP;
        float halo = exp(-max(length(vec2(oz, hp.y - VL_OY)) - VL_OR, 0.0) * 2.5);
        col = s * 0.1 * stone + amb * stone + g * lt.cool * 0.03 * rip +
              oc * (2.0 * rip + 5.0 * glare2) + lt.cool * halo * stone * 0.03 * (1.0 + lt.flare);
    } else if (tHit == tC) {
        // ribbed vault catching a little of the light below
        float beam = (1.0 - smoothstep(0.05, 0.3, abs(fract(hp.z / VL_SP) - 0.5) * VL_SP));
        float side = smoothstep(0.0, 4.0, abs(hp.x));
        col = amb * (0.6 + beam) * 1.5 + (lt.sun * 0.012 + lt.cool * 0.01) * beam * side;
    }
    return col;
}

vec3 osBody(vec2 uv, VisualUniforms u) {
    vec2 p = centered(uv, u.resolution);
    p.y = -p.y;
    float detail = osDetail(u);
    float haze = mix(0.45, 1.6, u.param0);
    float dustAmt = mix(0.2, 1.4, u.param2);
    float tw = mod(u.time, 600.0);

    // ---- camera: slow dolly down the nave, looking up toward the windows ----
    vec2 fl = osFlight(u, 0.3, -0.12);
    float rush = saturate((fl.y - 1.0) / 3.5);
    // the gaze wanders slowly between the windows, the nave and the vault
    float gz = sin(tw * 0.031) + 0.5 * sin(tw * 0.017 + 2.0);
    vec3 ro = vec3(0.7 + 0.7 * sin(tw * 0.023), 1.7 + 0.35 * sin(tw * 0.047 + 1.0), fl.x);
    vec3 ta = ro + vec3(-0.15 + 0.45 * gz, 0.2 + 0.14 * sin(tw * 0.026 + 0.5), 1.0);
    float roll = osBank(u, 0.035);
    vec3 rd = osCamera(ro, ta, roll, 1.2, p);
    float pix = 2.0 / (u.resolution.y * 1.2);

    VLLight lt;
    float boost = 1.0;
    lt.sun = palVisual(0.22, u) * vec3(1.0, 0.95, 0.85) * 1.3 * boost;
    // the stained glass shifts hue as the flight builds and bursts
    lt.paneA = palVisual(0.04 + 0.08 * rush, u) * boost;
    lt.paneB = palVisual(0.62 - 0.1 * rush, u) * boost;
    lt.paneC = palVisual(0.86 - 0.06 * rush, u) * boost;
    float cBeat = osCalmBeat(u);
    vec3 cool0 = palVisual(0.84 + 0.05 * sin(tw * 0.03) - 0.08 * rush, u) * 1.1;
    lt.cool = mix(cool0, atLuma(lt.paneA, max(luma(cool0), 1e-4)), 0.35 * cBeat);
    float lev = saturate(u.level);
    lt.eA = 0.6 * lev + 0.4 * vec4(bandAt(u, 0.04), bandAt(u, 0.30), bandAt(u, 0.12), bandAt(u, 0.46)) + 0.22 * cBeat;
    lt.eB = 0.6 * lev + 0.4 * vec4(bandAt(u, 0.21), bandAt(u, 0.55), bandAt(u, 0.08), bandAt(u, 0.38)) + 0.22 * cBeat;
    // sunlight direction (travel), swinging slowly over minutes
    lt.L = normalize(vec3(0.7, -0.6 + 0.05 * sin(tw * 0.011), -0.15 + 0.2 * sin(tw * 0.013)));
    lt.L2 = normalize(vec3(-0.55, -0.78, 0.22 + 0.12 * sin(tw * 0.017 + 1.0)));
    lt.cols = floor(mix(2.0, 4.0, u.param1) + 0.5);
    lt.tw = tw;
    lt.wave = ro.z - 6.0 + saturate(u.beatPhase) * 40.0;
    lt.bass = 0.15 + 0.15 * lev + 0.50 * u.bassImpact;
    lt.flare = 0.12 * lev + 0.12 * bandAt(u, 0.7) + 0.38 * cBeat;
    lt.pen = 0.012;
    lt.avgT = (lt.sun * 0.49 + (lt.paneA * 0.4 + lt.paneB * 0.35 + lt.paneC * 0.25) * 0.75) * 1.03;
    vec3 L = lt.L;
    vec3 amb = palVisual(0.97, u) * 0.012;

    // ---- geometry: floor, ceiling, walls, pillars ----
    float tF = rd.y < -1e-4 ? -ro.y / rd.y : 1e4;
    float tC = rd.y > 1e-4 ? (VL_CEIL - ro.y) / rd.y : 1e4;
    float tL = rd.x < -1e-4 ? (-VL_HW - ro.x) / rd.x : 1e4;
    float tR = rd.x > 1e-4 ? (VL_HW - ro.x) / rd.x : 1e4;
    float tmax = min(min(tF, tC), min(min(tL, tR), 70.0));

    vec4 tPl = vec4(tF, tC, tL, tR);
    vec2 pn, pc;
    float pcov;
    float tP = vlPillars(ro, rd, tmax, pix, vec2(1e4), pn, pc, pcov);
    bool edge = tP < tmax && pcov < 1.0;
    // the surface seen behind a pillar silhouette, or the pillar or plane hit
    float tEnd = min(tP, tmax);
    bool bgPillar = tP < tmax && !edge;
    vec2 pnB = pn;
    if (edge) {
        vec2 pcB;
        float covB;
        float tB = vlPillars(ro, rd, tmax, pix, pc, pnB, pcB, covB);
        bgPillar = tB < tmax && covB >= 0.5;
        tEnd = bgPillar ? tB : tmax;
    }
    vec3 col = vlShade(ro, rd, tEnd, bgPillar, pnB, tPl, pix, lt, amb, tw);
    vec3 colP = vec3(0.0);
    if (edge) colP = vlPillarCol(ro + rd * tP, pn, rd, lt, amb);
    float tHit = tEnd;
    // ---- volumetric march through the haze ----
    // The window footprint of one march step is prefiltered into the shaft
    // edges: q moves by dq per unit t, so each sample blurs by its own span.
    float sx = rd.x / L.x;
    float dq1 = length((rd - L * sx).zy);
    float sx2 = rd.x / lt.L2.x;
    float dq2 = length((rd - lt.L2 * sx2).zy);
    float span = min(tHit, 26.0);
    // short rays (a near wall or the floor) need fewer samples for the same
    // spacing, so the budget goes to the long looks down the nave
    int steps = int(mix(9.0, 15.0, detail) * (0.45 + 0.55 * saturate(span / 18.0)) + 0.5);
    // the dither pattern steps on each frame, so the trail feedback averages
    // it into smooth shafts
    float jit = 0.5 + 0.5 * (fract(vlIGN(floor(uv * u.resolution)) + 0.618034 * mod(floor(u.time * 60.0), 977.0)) - 0.5);
    float g = 0.55;
    float cth = -dot(rd, L);
    float ph = (1.0 - g * g) / pow(1.0 + g * g - 2.0 * g * cth, 1.5);
    ph = 0.35 + 0.3 * ph;
    float cth2 = -dot(rd, lt.L2);
    float ph2 = (1.0 - g * g) / pow(1.0 + g * g - 2.0 * g * cth2, 1.5);
    ph2 = 0.35 + 0.3 * ph2;
    vec3 scat = vec3(0.0);
    float T = 1.0;
    float sig = 0.035 * haze;
    float fs = float(steps);
    float bk = mix(0.85, 1.2, detail);
    float d = 0.0;
    float tFront = edge ? tP : 1e9;
    vec3 scatP = vec3(0.0);
    float TP = 1.0;
    for (int i = 0; i < 56; i++) {
        if (i >= steps) break;
        // samples crowd near the camera, where shafts are widest on screen
        float f = (float(i) + jit) / fs;
        float t = span * f * sqrt(f);
        float fn = f + 1.0 / fs;
        float dt = span * fn * sqrt(fn) - t;
        vec3 sp = ro + rd * t;
        // the smoke is low frequency: one lookup serves two samples
        if (i == (i / 2) * 2) d = vlHaze(ro + rd * (t + dt), tw) * haze;
        vec3 sa = vlShaft(sp, dt * dq1 * bk, lt);
        vec3 sb = vlSunB(sp, dt * dq2 * bk, lt);
        // haze right at the lens is faded out, so a shaft through the camera
        // never veils the frame
        float near = smoothstep(0.4, 2.8, t);
        scat += T * ((sa * ph * 0.42 + sb * ph2 * 0.45) * near + amb * 0.6) * d * dt;
        T *= exp(-sig * d * dt);
        if (t < tFront) { scatP = scat; TP = T; }
    }
    // beyond the march: haze glowing with the light it has gathered down
    // the nave, so the far end is luminous rather than black
    float rest = max(tHit - span, 0.0);
    float Tr = exp(-sig * 0.6 * rest);
    vec3 farGlow = (lt.sun * 0.045 * 1.0 + lt.cool * 0.012 * (1.0 + lt.flare)) * haze + amb * 3.0;
    col = col * T * Tr + scat + farGlow * (1.0 - Tr) * T;
    if (edge) {
        float TrP = exp(-sig * 0.6 * max(tP - span, 0.0));
        col = mix(col, colP * TP * TrP + scatP + farGlow * (1.0 - TrP) * TP, pcov);
        tHit = pcov >= 0.5 ? tP : tHit;
    }

    // ---- dust: motes on planes across the hall, lit only in the shafts ----
    int planes = osSteps(5.0, 16.0, detail);
    if (rd.z > 0.05) {
        float dz = 0.45;
        float j0 = floor(ro.z / dz) + 2.0;
        float focus = 3.5;
        float keep = 0.06 + 0.2 * dustAmt;
        for (int i = 0; i < 22; i++) {
            if (i >= planes) break;
            float pz = (j0 + float(i)) * dz;
            float t = (pz - ro.z) / rd.z;
            if (t > tHit) break;
            if (t < 0.9) continue;
            vec3 q = ro + rd * t;
            float jid = mod(j0 + float(i), 257.0);
            vec2 drift = vec2(0.12 * sin(tw * 0.07 + jid), -0.025 * tw);
            vec2 gq = (q.xy - drift) / 0.42;
            vec2 c = floor(gq);
            vec2 h = hash22(mod(c, 251.0) + jid * vec2(0.37, 1.91));
            if (h.x > keep) continue;
            vec2 wob = 0.05 * vec2(sin(tw * (0.3 + h.y) + h.x * 20.0), cos(tw * (0.23 + h.x) + h.y * 17.0));
            vec2 mp = (c + 0.3 + 0.4 * hash22(c + jid)) * 0.42 + drift + wob;
            vec3 mpos = vec3(mp, pz);
            // Reject dust outside the Gaussian before tracing both light paths.
            vec2 delta = q.xy - mp;
            float r = 0.003 + 0.003 * h.y;
            float coc = min(0.03 * abs(t - focus) / max(t, 0.5), 0.05);
            float w = max(max(r, t * pix * 0.8), coc);
            float d2 = dot(delta, delta);
            if (d2 > 18.0 * w * w) continue;
            vec3 s = vlSunA(mpos, 0.0, lt) * ph + vlSunB(mpos, 0.0, lt) * ph2;
            if (s.r + s.g + s.b <= 0.0) continue;
            float k = exp(-d2 / (w * w)) * (r * r) / (w * w);
            float tws = 0.5 + 0.5 * sin(tw * (0.7 + 1.0 * h.y) + h.x * 90.0);
            vec3 mc = peakWhite(s, 0.08 + 0.1 * lev * tws);
            float br = 0.25 + 1.5 * h.y * h.y;
            col += mc * k * br * (0.7 + 0.3 * lev * tws) * 34.0;
        }
    }
    return vlOffRed(max(col, vec3(0.0)));
}

// Reds stay off saturated red through the vivid present (common.glsl).
vec3 visual(vec2 uv, VisualUniforms u) { return osOffRed(osBody(uv, u)); }

in vec2 vUV;
layout(location=0) out vec4 fragColor;
void main() {
    fragColor = vec4(suppressGreenCast(visual(vUV, u)), 1.0);
}
