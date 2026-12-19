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
// Wave Cascade: a live glass ribbon of the spectrum runs along the lip of a
// dark waterfall of light. The curtain below is made of fine falling strands
// whose clumps stretch as they accelerate; the flow runs at a slow, steady rate and
// the smoothed level, with a trace of spectrum, sets how brightly the water
// pours, so the curtain glows and fades rather than flickering. On each beat a
// sheet of the ribbon shears off as a faint veil, falls, breaks into rivulets
// and lights up slowly as it settles into glowing strata on a mirror pool.
// Every beat a dim torrent runs down one column of the falls; where it
// lands, a small crown of spray, a soft mist bloom and a faint ring across the
// slowly rippling pool, all fading out before the next one is due. No onset flashes.
// The palette never shifts with the beat or the timbre, and under the vivid
// palette tour the colours change hue but keep their brightness.
// param0 Fall Speed ; param1 Sheet Life ; param2 Spray

#define WC_TOP 0.17
#define WC_FLOOR 0.80
#define WC_LAND 0.9

// The palette read without osPalVisual's per-beat and spectral-centroid hue
// nudge (common.glsl), and with its brightness evened out, so the falls never
// shifts colour with the beat or the timbre and the vivid palette tour's
// cross-fades change hue, not brightness (manifest mode has no nudge or tour).
vec3 wcPalStill(float t, VisualUniforms u) {
    if (u.palette.x >= 0.0) return palVisual(t, u);
    vec3 c = palVisual(t - 0.015 * u.beatPhase - 0.08 * u.spectralCentroid, u);
    return c * pow(0.3 / max(dot(c, vec3(0.2126, 0.7152, 0.0722)), 0.02), 0.75);
}

// The palette is read once per pixel at its five stops and blended locally,
// and the spectrum once at 32 points (each the mean of two neighbouring
// bands) and read back with linear weights: library palette and band reads
// walk the whole stop table or uniform array every call, and the scene is
// drawn twice per pool pixel.
struct WcPal { vec3 c0; vec3 c1; vec3 c2; vec3 c3; vec3 c4; };

WcPal wcPalLoad(VisualUniforms u) {
    WcPal P;
    P.c0 = wcPalStill(0.0, u);
    P.c1 = wcPalStill(0.26, u);
    P.c2 = wcPalStill(0.52, u);
    P.c3 = wcPalStill(0.78, u);
    P.c4 = wcPalStill(0.999, u);
    return P;
}

vec3 wcPal(WcPal P, float t) {
    t = fract(t) * 4.0;
    vec3 c = mix(P.c0, P.c1, smoothstep(0.0, 1.0, t));
    c = mix(c, P.c2, smoothstep(1.0, 2.0, t));
    c = mix(c, P.c3, smoothstep(2.0, 3.0, t));
    return mix(c, P.c4, smoothstep(3.0, 4.0, t));
}

vec3 wcFog(WcPal P, float t, VisualUniforms u) {
    vec3 c = wcPal(P, t + 0.04 * u.spectralCentroid);
    return mix(vec3(luma(c) * 0.62), c, 0.42);
}

vec3 wcTreble(WcPal P, float t, VisualUniforms u) {
    return peakWhite(wcPal(P, 0.62 + t * 0.28 + 0.10 * u.spectralCentroid), 0.03);
}

struct WcBands { vec4 b0; vec4 b1; vec4 b2; vec4 b3; vec4 b4; vec4 b5; vec4 b6; vec4 b7; };

vec4 wcBands4(VisualUniforms u, int k) {
    return 0.5 * vec4(band(u, k) + band(u, k + 1), band(u, k + 2) + band(u, k + 3),
                      band(u, k + 4) + band(u, k + 5), band(u, k + 6) + band(u, k + 7));
}

WcBands wcBandsLoad(VisualUniforms u) {
    WcBands B;
    B.b0 = wcBands4(u, 0);
    B.b1 = wcBands4(u, 8);
    B.b2 = wcBands4(u, 16);
    B.b3 = wcBands4(u, 24);
    B.b4 = wcBands4(u, 32);
    B.b5 = wcBands4(u, 40);
    B.b6 = wcBands4(u, 48);
    B.b7 = wcBands4(u, 56);
    return B;
}

// f in 0..1 across the spectrum, as bandAt.
float wcBand(WcBands B, float f) {
    float x = clamp((saturate(f) * float(NBANDS - 1) - 0.5) * 0.5, 0.0, 31.0);
    vec4 k = vec4(0.0, 1.0, 2.0, 3.0);
    return dot(B.b0, max(1.0 - abs(x - k), 0.0)) + dot(B.b1, max(1.0 - abs(x - 4.0 - k), 0.0))
         + dot(B.b2, max(1.0 - abs(x - 8.0 - k), 0.0)) + dot(B.b3, max(1.0 - abs(x - 12.0 - k), 0.0))
         + dot(B.b4, max(1.0 - abs(x - 16.0 - k), 0.0)) + dot(B.b5, max(1.0 - abs(x - 20.0 - k), 0.0))
         + dot(B.b6, max(1.0 - abs(x - 24.0 - k), 0.0)) + dot(B.b7, max(1.0 - abs(x - 28.0 - k), 0.0));
}

// Shape of a sheet (screen units before amplitude) and its x-derivative from
// the sine terms. Frozen sheets read a noise pseudo-spectrum keyed by seed; the
// live trace blends in the real spectrum. phase drives the sine terms so the
// live trace morphs smoothly within a beat.
vec2 wcShape(float x, float seed, float phase, float live, float tw, WcBands B, VisualUniforms u) {
    float b = vnoise(vec2(x * 6.5, seed * 17.31)) * 1.3;
    if (live > 0.0) {
        float liveB = wcBand(B, fract(x * 0.82 + 0.03 * sin(tw * 0.31)));
        b = mix(b, liveB * 1.6, live);
    }
    float hi = 0.08 * (0.4 + live * 0.3);
    float a1 = x * 9.0 + phase * 2.7, a2 = x * 23.0 - phase * 5.1, a3 = x * 57.0 + phase * 9.3;
    float w = sin(a1) * 0.42 + sin(a2) * 0.22 + sin(a3) * hi;
    float dw = cos(a1) * 3.78 + cos(a2) * 5.06 + cos(a3) * 57.0 * hi;
    float k = 0.28 + 0.85 * b;
    return vec2(w * k, dw * k);
}

// Glossy ribbon of thickness th whose top edge is at signed distance d.
// slope is dy/dx of the edge and tilt how far the face is turned up or down
// by its twist; returns the lit colour for albedo sc.
vec3 wcRibbon(float d, float th, float slope, float tilt, vec3 sc, float px) {
    float inside = smoothstep(-px, px, d) * (1.0 - smoothstep(th - px, th + px, d));
    if (inside <= 0.0) return vec3(0.0);
    float v = clamp(d / max(th, 1e-4), 0.0, 1.0);
    // Screen y points down, so the top edge faces up (negative y).
    vec3 n = normalize(vec3(-slope * 1.4, (v - 0.5) * 1.4 + tilt, 1.0));
    vec3 L = vec3(-0.4246, -0.7077, 0.5662);   // upper-left key light
    vec3 H = vec3(-0.2309, -0.3849, 0.8937);   // normalize(L + view)
    float diff = max(dot(n, L), 0.0);
    float spec = pow(max(dot(n, H), 0.0), 42.0);
    float rim = sq(1.0 - n.z);
    vec3 c = sc * (0.30 + 1.10 * diff) + mix(vec3(1.0), sc, 0.3) * spec * 3.2 + sc * rim * 1.2;
    return c * inside;
}

// One layer of falling strands: thin rivulets in jittered columns, carrying
// clumps of water that run down and stretch as they accelerate (the texture
// coordinate runs with the square root of the fall). wid is the line width in
// cell units: wide lines read as near, out-of-focus water.
float wcStrands(float xs, float fall, float run, float cols, float wid, float seed) {
    float cx = xs * cols + seed;
    float id = floor(cx);
    float h = hash21(vec2(id, seed * 7.1));
    float h2 = hash21(vec2(id * 1.7 + 3.0, seed + 1.0));
    float off = cx - id - (0.3 + 0.4 * h);
    float w = wid * (0.6 + 0.8 * h2);
    float line = exp(-off * off / (w * w));
    float v = sqrt(fall + 0.015) * (5.0 + 3.0 * h) - run * (0.9 + 0.6 * h2);
    float clump = smoothstep(0.32, 0.88, vnoise(vec2(id * 3.7 + seed, v * 2.4)));
    return line * (2.0 + 0.8 * clump) * (0.3 + 0.7 * h2);
}

// Torrent for the bass hit j beats ago: column x (aspect units), strength and
// age in beats. Bar downbeats are wider and stronger.
vec3 wcHero(float seedN, float j, float ph, VisualUniforms u) {
    float n = seedN - j;
    float down = 1.0 - step(0.5, mod(n, 4.0));
    float k = (0.75 + 0.25 * down) * (0.18 + 0.08 * u.level);
    float x = 0.18 + 0.64 * hash11(mod(n, 512.0) * 0.731 + 0.37);
    return vec3(x, k, ph + j);
}

// Each torrent takes its own colour from the warm end of the palette, so
// successive plunges read as different water.
vec3 wcHeroC(WcPal P, float seedN, float j) {
    return wcPal(P, 0.68 + 0.22 * hash11(mod(seedN - j, 512.0) * 0.531 + 0.11));
}

// Everything above the pool line: the dark backdrop, the strand curtain, the
// torrents, the falling sheets and the live trace. Called once per pixel, and
// for the pool with mirrored uv.
vec3 wcScene(vec2 uv, float g, float life, int nSheets, float detail, float aspect,
             float tw, float run, float flow, float px, WcPal P, WcBands B, VisualUniforms u) {
    float cbS = (0.3 + 0.4 * u.level) * (0.5 + vnoise(vec2(uv.x * 6.5, tw * 0.05)));
    float cb = mix(cbS, wcBand(B, uv.x), 0.1);
    float seedN = floor(u.beatCount);
    float ph = clamp(u.beatPhase, 0.0, 1.0);
    float xs = uv.x * aspect;

    // Live trace position here, for the curtain and the backlight.
    float mPhase = tw * 0.25;
    vec2 mShape = wcShape(uv.x, 0.0, mPhase, 0.15, tw, B, u);
    float mAmp = 0.10 * (0.71 + 0.34 * u.level + 0.12 * u.onset);
    float yM = WC_TOP + wcShape(uv.x, 0.0, mPhase, 0.0, tw, B, u).x * mAmp;
    float below = uv.y - yM;
    float belowT = uv.y - (WC_TOP + mShape.x * mAmp);

    vec3 fogC = mix(wcFog(P, 0.55 + 0.10 * u.spectralCentroid, u), wcPal(P, 0.12 + 0.2 * uv.x), 0.5);
    vec3 col = fogC * (0.006 + 0.012 * smoothstep(0.0, 0.8, uv.y));

    // ---- the curtain: three depths of falling strands ----
    float riv = 0.0;
    vec3 heroLight = vec3(0.0);
    if (below > -0.01) {
        float fall = max(below, 0.0);
        float lip = smoothstep(-0.01, 0.02, below);
        float depthFade = exp(-fall * 1.3);
        float far = detail < -0.5 ? 0.0 : wcStrands(xs, fall, run * 0.55, 95.0, 0.08, 3.0);
        float mid = wcStrands(xs, fall, run * 0.8, 38.0, 0.06, 11.0);
        float near = 0.0;
        if (detail > 0.5) near = wcStrands(xs + 0.05 * sin(tw * 0.07), fall, run * 1.15, 11.0, 0.16, 23.0);
        else if (detail > -0.5) mid = mix(mid, wcStrands(xs, fall, run * 0.8, 17.0, 0.12, 5.0), 0.35);
        riv = mid;
        float pour = (0.6 + 0.3 * cb) * lip;
        vec3 farC = mix(fogC, wcPal(P, 0.02 + 0.12 * uv.x), 0.6);
        vec3 midC = mix(wcPal(P, 0.30 + 0.35 * uv.x), wcPal(P, 0.12), smoothstep(0.0, 0.6, fall));
        vec3 nearC = wcPal(P, 0.42 + 0.2 * uv.x);
        col += farC * far * pour * 0.055 * (0.5 + depthFade);
        col += midC * mid * pour * (0.04 + 0.08 * depthFade) * (0.7 + 0.3 * flow);
        col += nearC * near * pour * 0.05;
        // a soft sheen of the water body behind the strands
        col += midC * lip * exp(-fall * 3.0) * (0.03 + 0.05 * cb);

        // ---- torrents: each bass hit plunges down one column ----
        for (int j = 0; j < 2; ++j) {
            vec3 hh = wcHero(seedN, float(j), ph, u);
            vec3 heroC = wcHeroC(P, seedN, float(j));
            float a = hh.z;
            float dx = (xs - hh.x * aspect);
            float down = step(0.75, hh.y);
            float w = mix(0.035, 0.045, down);
            float colM = exp(-dx * dx / (w * w));
            if (a > 2.0) continue;
            float f = min(1.0, a / WC_LAND);
            // a ragged front: each rivulet's head runs a little ahead or behind
            float yF = yM + (WC_FLOOR - yM) * f
                     + (detail < -0.5 ? 0.0 : 0.05 * (vnoise(vec2(xs * 38.0, mod(seedN - float(j), 512.0) * 1.3)) - 0.5) * (1.0 - f * f));
            if (colM < 0.003) continue;
            float body = smoothstep(yF + 0.012, yF - 0.03, uv.y) * lip;
            float thin = 1.0 - smoothstep(WC_LAND, 2.0, a);
            float tor = hh.y * colM * body * thin;
            float crest = hh.y * colM * exp(-abs(uv.y - yF) * 45.0) * (1.0 - smoothstep(0.8, 1.0, f));
            // the torrent is the curtain's own strands running hot, with a white-hot core
            float rush = mid + 0.6 * far + near * 0.35;
            heroLight += heroC * (tor * (0.07 + 0.08 * rush) + crest * 0.15 * rush);
            heroLight += peakWhite(heroC, 0.55) * tor * exp(-dx * dx / (w * w * 0.04)) * (0.05 + 0.05 * mid);
            // volumetric spill: the torrent lights the mist around it
            heroLight += heroC * hh.y * exp(-dx * dx / (w * w * 5.0)) * body * thin * 0.035;
        }
        col += heroLight * 0.5;

        // backlit spray: slow clouds of palette light drifting behind the
        // strands, cool at the lip and deepening as the water falls
        float cn = vnoise(vec2(xs * 2.3 - tw * 0.04, fall * 2.6 - run * 0.30));
        float cn2 = vnoise(vec2(xs * 5.7 + 7.0, fall * 5.5 - run * 0.55));
        float cloud = smoothstep(0.32, 0.85, 0.65 * cn + 0.35 * cn2);
        vec3 cloudC = mix(wcPal(P, 0.36 + 0.22 * uv.x + 0.06 * sin(tw * 0.09)),
                          wcPal(P, 0.02 + 0.20 * uv.x + 0.06 * u.spectralCentroid), smoothstep(0.0, 0.5, fall));
        col += cloudC * cloud * lip * exp(-fall * 1.2)
             * (0.08 + 0.05 * u.level) * (0.7 + 0.4 * cb);
    } else {
        // Backlight haze over the lip of the falls.
        col += wcPal(P, 0.4 + 0.3 * uv.x) * exp(below * 18.0) * 0.07 * (0.8 + 0.3 * u.level);
    }

    // ---- falling sheets: one detaches per beat and breaks into rivulets ----
    vec3 spill = vec3(0.0);
    for (int j = 0; j < 7; ++j) {
        if (j >= nSheets) break;
        float fj = float(j);
        float age = ph + fj;
        float seed = mod(seedN - fj, 512.0);
        float yFall = WC_TOP + 0.15 * g * age * age;
        float yStack = WC_FLOOR - 0.006 - 0.075 / (1.0 + 0.5 * age * age);
        float yj = min(yFall, yStack);
        float settled = smoothstep(-0.02, 0.01, yFall - yStack);
        float d0 = uv.y - yj;
        float vel = 0.3 * g * age * (1.0 - settled);
        float veilLen = min(0.015 + vel * 0.5, 0.13);
        // falling sheets come toward the viewer: they widen with a slight drift
        float grow = 1.0 + 0.09 * age;
        float reach = 0.105 * grow * exp(-age * 0.30) * (0.71 + 0.34 * u.level + 0.12 * u.onset);
        if (d0 < -reach - 0.04 - 3.0 * veilLen || d0 > reach + 0.13) continue;
        float xq = 0.5 + (uv.x - 0.5) / grow + age * 0.010;
        float live = 1.0 - smoothstep(0.0, 0.45, age);
        float amp = 0.085 * grow * exp(-age * 0.30) * (0.71 + 0.34 * u.level + 0.12 * u.onset) * mix(1.0, 0.45, settled);
        vec2 sh = wcShape(xq, seed, seed + live * ph, live, tw, B, u);
        float ys = yj + sh.x * amp;
        float slope = sh.y * amp / (aspect * grow);
        float d = uv.y - ys;

        float fade = exp(-age * life) * (1.0 - 0.7 * settled)
                   * (1.0 - smoothstep(float(nSheets) - 2.2, float(nSheets), age));
        // sheets keep to the cool end of the palette; the warm accent belongs to the torrents
        vec3 sc = wcPal(P, fract(0.92 + 0.62 * fract(seed * 0.137 + 0.08 * xq)));
        sc = accentize(sc, u.accent, 0.08);
        // the sheet twists as it falls: face width and tilt follow a slow twist
        float tw0 = xq * 5.0 + seed * 1.37 + age * 1.1;
        float twc = cos(tw0);
        float opn = smoothstep(0.0, 2.0, age) * (1.0 - settled);
        float th = (mix(0.0045, 0.008 + 0.042 * abs(twc), opn) + 0.004 * settled) * grow;
        vec3 c = wcRibbon(d, th, slope, sin(tw0) * 0.9 * opn, sc, px) * 1.1;
        // soft glow and motion streaks trailing up toward where it came from
        float dm = d - th * 0.5;
        c += sc * (exp(-abs(dm) * 90.0) * 0.16 + exp(-abs(dm) * 30.0) * 0.06);
        if (d < 0.0 && vel > 0.0) {
            float st = vnoise(vec2(xq * aspect * 70.0, seed * 3.1));
            float st2 = detail < -0.5 ? 0.5 : vnoise(vec2(xq * aspect * 18.0 + 4.0, uv.y * 6.0 + seed));
            float veil = max(exp(d / veilLen) - 0.05, 0.0) * 1.05;
            c += sc * veil * (0.10 + 0.45 * st * st + 0.15 * st2) * smoothstep(0.0, 0.3, vel);
        }
        // mid-fall the sheet tears into the rivulets of the curtain
        float tear = smoothstep(0.7, 2.6, age) * (1.0 - settled);
        c *= mix(1.0, 0.12 + 1.3 * riv, tear);
        c *= fade * (0.75 + 0.25 * cb);
        // while it drops fast the sheet is a faint veil, then it lights up again
        // slowly once it has settled on the pool
        float lit = smoothstep(0.0, 2.0, yFall - yStack);
        float capL = mix(0.02, 0.3, lit);
        float lc = dot(c, vec3(0.2126, 0.7152, 0.0722));
        col += c * min(1.0, capL / max(lc, 1e-4));
        spill += sc * exp(-abs(d0) * 9.0) * (1.0 - smoothstep(0.08, 0.12, abs(d0))) * fade * mix(0.25, 1.0, settled);
    }
    // sheets light the falling curtain behind them
    col += spill * (0.03 + 0.5 * riv) * 0.22;

    // ---- live trace: hot glass tube ----
    float mSlope = mShape.y * mAmp / aspect;
    vec3 mc = wcPal(P, fract(uv.x * 0.7 + 0.10 * u.spectralCentroid));
    float hot = 1.0 + 0.5 * cb;
    float mth = 0.0065;
    col += wcRibbon(belowT + mth * 0.5, mth, mSlope, 0.0, mc, px) * 1.5 * hot;
    col += mc * exp(-abs(belowT) * 50.0) * (0.25 + 0.15 * u.level);
    // the torrent's source flares white-gold on the lip
    vec3 h0 = wcHero(seedN, 0.0, ph, u);
    float lx = (xs - h0.x * aspect);
    col += peakWhite(wcHeroC(P, seedN, 0.0), 0.5) * h0.y * exp(-lx * lx * 60.0) * exp(-abs(below) * 120.0)
         * smoothstep(0.0, 0.4, ph) * exp(-ph * 1.5) * 0.3;
    return col;
}

vec3 osBody(vec2 uv, VisualUniforms u) {
    float g = mix(0.22, 0.62, u.param0);
    float life = mix(0.55, 0.30, u.param1); // decay rate (lower = longer life)
    float sprayAmt = mix(0.3, 1.4, u.param2);
    float detail = osDetail(u);
    WcPal P = wcPalLoad(u);
    WcBands B = wcBandsLoad(u);
    int nSheets = osSteps(4.0, 6.0, detail);
    // uv.y increases down the frame: the trace lives at small y, the pool at large y.
    float aspect = u.resolution.x / max(u.resolution.y, 1.0);
    float px = 1.2 / max(u.resolution.y, 1.0);
    float tw = mod(u.time, 628.31853);
    float seedN = floor(u.beatCount);
    float ph = clamp(u.beatPhase, 0.0, 1.0);
    // Flow of the curtain: cruise, build, surge, brake, drift with the beat profile.
    float run = mod(tw * 0.13, 1024.0);
    float flow = 0.5;
    vec3 h0 = wcHero(seedN, 0.0, ph, u);
    vec3 h1 = wcHero(seedN, 1.0, ph, u);
    vec3 hc0 = wcHeroC(P, seedN, 0.0);
    vec3 hc1 = wcHeroC(P, seedN, 1.0);

    vec3 col;
    if (uv.y < WC_FLOOR) {
        col = wcScene(uv, g, life, nSheets, detail, aspect, tw, run, flow, px, P, B, u);
    } else {
        // ---- mirror pool: rippled reflection of the cascade ----
        float pz = (uv.y - WC_FLOOR) / (1.0 - WC_FLOOR);
        float rip = vnoise(vec2(uv.x * aspect * 7.0, 3.0 / (pz + 0.08) - tw * 0.12)) - 0.5;
        float rip2 = vnoise(vec2(uv.x * aspect * 23.0 + 5.0, 6.0 / (pz + 0.08) - tw * 0.16)) - 0.5;
        float wob = (rip + 0.5 * rip2) * (0.25 + pz) * 1.0;
        // rings spreading from where the torrents land
        float ring = 0.0;
        vec3 ringC = vec3(0.0);
        for (int j = 0; j < 2; ++j) {
            vec3 hh = j == 0 ? h0 : h1;
            float ts = hh.z - WC_LAND;
            if (ts <= 0.0) continue;
            vec2 rp = vec2((uv.x - hh.x) * aspect, pz * 0.55);
            float rr = length(rp);
            float rad = 0.04 + 0.62 * sqrt(ts);
            float wv = exp(-abs(rr - rad) * (70.0 - 30.0 * pz)) * hh.y * exp(-ts * 1.7) * (1.0 - smoothstep(0.3, 1.1, ts));
            float rw = wv * (0.7 + 0.6 * sin((rr - rad) * 160.0));
            ring += rw;
            ringC += (j == 0 ? hc0 : hc1) * rw;
        }
        wob += ring * 0.5;
        vec2 q = vec2(uv.x + wob * 0.006, WC_FLOOR - (uv.y - WC_FLOOR) * 2.2 + wob * 0.015 * pz);
        float fres = mix(0.5, 0.2, sqrt(pz));
        col = wcScene(q, g, life, nSheets - 2, -1.0, aspect, tw, run, flow, px * (1.0 + 4.0 * pz), P, B, u) * fres;
        // glossy pool body lit by the bass
        float pool = exp(-pz * 5.0);
        float pm = vnoise(vec2(uv.x * aspect * 3.0, pz * 4.0 - tw * 0.2));
        col += wcPal(P, fract(0.18 + tw * 0.004)) * pool * (0.05 + 0.06 * u.level) * (0.4 + 0.8 * pm);
        col += mix(ringC, wcPal(P, 0.95) * ring, 0.35 + 0.4 * pz) * 0.08 * (1.0 - 0.5 * pz);
        col += wcPal(P, 0.6) * 0.004;
    }

    // ---- impact mist where the water meets the pool, blooming at each landing ----
    float my = (uv.y - WC_FLOOR) * 16.0;
    float mistBand = exp(-my * my);
    float bloom = 0.0;
    vec3 bloomC = vec3(0.0);
    for (int j = 0; j < 2; ++j) {
        vec3 hh = j == 0 ? h0 : h1;
        float ts = hh.z - WC_LAND;
        if (ts <= -0.05) continue;
        float dx = (uv.x - hh.x) * aspect;
        float sz = 0.05 + 0.16 * smoothstep(0.0, 1.0, ts);
        float dy = (uv.y - WC_FLOOR + 0.035 + 0.07 * ts) / (sz * 0.9);
        float m = exp(-dx * dx / (sz * sz * 1.6) - dy * dy);
        float bm = m * hh.y * smoothstep(-0.05, 0.4, ts) * exp(-max(ts, 0.0) * 1.2) * (1.0 - smoothstep(0.4, 1.1, ts));
        bloom += bm;
        bloomC += (j == 0 ? hc0 : hc1) * bm;
    }
    if (mistBand + bloom > 0.01) {
        float mn = vnoise(vec2(uv.x * aspect * 9.0, uv.y * 16.0 + tw * 0.2));
        float mn2 = vnoise(vec2(uv.x * aspect * 4.0 - tw * 0.1, uv.y * 7.0 + tw * 0.25));
        col += wcPal(P, 0.45) * mistBand * (0.06 + 0.12 * mn) * (0.8 + 0.2 * u.level);
        col += mix(bloomC, vec3(bloom), 0.2) * (0.25 + 0.65 * mn2 * mn2) * 0.08;
    }

    // ---- splash crowns: droplets thrown up where each torrent lands ----
    int nDrop = osSteps(8.0, 16.0, detail);
    for (int j = 0; j < 2; ++j) {
        vec3 hh = j == 0 ? h0 : h1;
        vec3 heroC = j == 0 ? hc0 : hc1;
        float ts = hh.z - WC_LAND;
        if (ts <= 0.0) continue;
        float nk = mod(seedN - float(j), 512.0);
        float gain = hh.y * (0.6 + 0.4 * sprayAmt) * (1.0 - smoothstep(0.45, 0.95, ts));
        vec2 base = vec2(hh.x * aspect, WC_FLOOR - 0.004);
        // the crown never leaves this box, so most pixels skip the droplets
        if (gain < 0.01 || abs(uv.x * aspect - base.x) > 0.62 * ts + 0.03 || uv.y < WC_FLOOR - 0.42 || uv.y > WC_FLOOR + 0.02) continue;
        for (int i = 0; i < 20; ++i) {
            if (i >= nDrop) break;
            float fi = float(i);
            vec2 h = hash22(vec2(fi * 2.31 + 0.7, nk * 1.37));
            float vx = (h.x - 0.5) * (0.6 + 0.5 * hh.y);
            float vy = (0.32 + 0.6 * h.y * h.y) * (0.7 + 0.45 * hh.y);
            float G = 1.5;
            float tl = 2.0 * vy / G;
            if (ts > tl) continue;
            float t0 = max(ts - 0.022, 0.0);
            vec2 p1 = base + vec2(vx * ts, -vy * ts + 0.5 * G * ts * ts);
            vec2 p0 = base + vec2(vx * t0, -vy * t0 + 0.5 * G * t0 * t0);
            vec2 pa = vec2(uv.x * aspect, uv.y) - p0;
            vec2 ba = p1 - p0;
            float hb = clamp(dot(pa, ba) / max(dot(ba, ba), 1e-6), 0.0, 1.0);
            float dist = length(pa - ba * hb);
            if (dist > 0.02) continue;
            float r = 0.0018 + 0.0034 * fract(h.x * 7.3);
            float life01 = ts / tl;
            float e = (1.0 - life01 * life01) * gain;
            col += peakWhite(heroC, 0.35 + 0.4 * hb) * (smoothstep(r, r * 0.3, dist) * 0.5
                 + exp(-dist * 260.0) * 0.18) * e;
        }
    }

    // ---- onset spray: droplets flung off the newest detachment, with depth of field ----
    int nSpray = osSteps(6.0, 18.0, detail);
    float sprayFade = exp(-ph * 2.2) * (1.0 - smoothstep(0.7, 1.0, ph));
    float sprayGain = (0.052 + 0.11 * u.level + 0.115 * u.onset) * sprayAmt * sprayFade;
    if (sprayGain > 0.002) {
        float sk = mod(seedN, 512.0);
        for (int i = 0; i < 24; ++i) {
            if (i >= nSpray) break;
            float fi = float(i);
            vec2 h = hash22(vec2(fi * 1.91, sk * 3.7));
            float hz = hash21(vec2(fi * 5.3 + 1.0, sk * 1.3));
            float sx = h.x + (h.y - 0.5) * 0.35 * ph;
            float sy = WC_TOP - 0.02 - (0.28 * h.y) * ph + 0.42 * ph * ph;
            vec2 dv = uv - vec2(sx, sy);
            dv.x *= aspect;
            float r = mix(0.0025, 0.016, hz * hz * hz);
            float dist = length(dv);
            if (dist > r * 1.6) continue;
            float disc = 1.0 - smoothstep(r * 0.55, r, dist);
            float ring = exp(-abs(dist - r * 0.8) / (r * 0.12)) * 0.3 * step(0.006, r);
            float e = (0.0025 / r);
            col += wcTreble(P, fract(fi * 0.083), u) * (disc + ring) * e * e * sprayGain * 1.4;
        }
    }

    // ---- near layer: slow, soft bokeh drifting in front ----
    int nBokeh = osSteps(3.0, 7.0, detail);
    for (int i = 0; i < 7; ++i) {
        if (i >= nBokeh) break;
        float fi = float(i);
        vec2 h = hash22(vec2(fi * 7.13 + 2.0, 11.7));
        float yb = fract(h.y - tw * 0.006 * (0.5 + h.x));
        vec2 bc = vec2(h.x + 0.04 * sin(tw * 0.05 + fi * 1.7), yb * 1.2 - 0.1);
        vec2 dv = uv - bc;
        dv.x *= aspect;
        float r = 0.05 + 0.06 * fract(h.x * 13.1);
        float dist = length(dv);
        if (dist > r * 1.1) continue;
        float disc = 1.0 - smoothstep(r * 0.86, r, dist);
        float edge = exp(-abs(dist - r * 0.93) * 120.0) * 0.6;
        float win = sin(3.14159 * clamp(yb, 0.0, 1.0));
        col += wcPal(P, fract(0.5 + fi * 0.137)) * (disc * 0.5 + edge) * win
             * 0.018 * (1.0 + 0.2 * u.level);
    }

    // mist rising off the lip into the dark above, thicker while the falls run hard
    if (uv.y < WC_TOP) {
        float above = (WC_TOP - uv.y) / WC_TOP;
        float mn = vnoise(vec2(uv.x * aspect * 3.0 + tw * 0.05, uv.y * 6.0 + tw * 0.35));
        col += mix(wcPal(P, 0.55), wcPal(P, 0.95), above) * exp(-above * 2.2)
             * (0.03 + 0.06 * mn * mn) * (0.6 + 0.7 * flow);
    }

    // frame falloff
    vec2 c = uv - vec2(0.5, 0.46);
    col *= 1.0 - dot(c, c) * 0.7;

    return col; // LINEAR HDR
}

// Reds stay off saturated red through the vivid present (common.glsl).
vec3 visual(vec2 uv, VisualUniforms u) { return osOffRed(osBody(uv, u)); }

in vec2 vUV;
layout(location=0) out vec4 fragColor;
void main() {
    fragColor = vec4(suppressGreenCast(visual(vUV, u)), 1.0);
}
