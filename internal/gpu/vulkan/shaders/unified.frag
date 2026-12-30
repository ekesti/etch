#version 460 core
#extension GL_EXT_nonuniform_qualifier : require
#extension GL_EXT_samplerless_texture_functions : require

#include "common.glsl"

layout(push_constant) uniform PC { FrameUniforms u; };

layout(std430, set = 0, binding = 0)  readonly buffer ItemsBuf  { Item items[]; };
layout(std430, set = 0, binding = 2)  readonly buffer XfBuf     { TransformGPU xforms[]; };
layout(std430, set = 0, binding = 3)  readonly buffer ClipBuf   { ClipNode clips[]; };
layout(std430, set = 0, binding = 4)  readonly buffer ParamBuf  { ParamEntry params[]; };
layout(std430, set = 0, binding = 5)  readonly buffer GlyphIBuf { uvec2 glyphInsts[]; };
layout(std430, set = 0, binding = 6)  readonly buffer GlyphMBuf { GlyphMetric glyphMetrics[]; };
layout(std430, set = 0, binding = 7)  readonly buffer ShapeBuf  { CurveShapeGPU curveShapes[]; };
layout(std430, set = 0, binding = 8)  readonly buffer SegBuf    { CurveSegGPU curveSegs[]; };
layout(std430, set = 0, binding = 9)  readonly buffer BandBuf   { CurveBandGPU curveBands[]; };
layout(std430, set = 0, binding = 10) readonly buffer IdxBuf    { uint curveIndices[]; };
layout(std430, set = 0, binding = 11) readonly buffer BrushBuf  { BrushGPU brushes[]; };
layout(std430, set = 0, binding = 12) readonly buffer StopBuf   { GradientStopGPU gradStops[]; };
layout(std430, set = 0, binding = 17) readonly buffer SlotMapB  { uint texSlotMap[]; };
layout(std430, set = 0, binding = 18) readonly buffer TexMetaB  { TexMeta texMetas[]; };

layout(set = 1, binding = 0) uniform texture2D u_tex[96];
layout(set = 1, binding = 1) uniform sampler u_sampLinear;
layout(set = 1, binding = 2) uniform sampler u_sampNearest;

layout(location = 0) flat in uint v_rawId;
#ifdef DUAL_SRC_SUBPIXEL
layout(location = 0, index = 0) out vec4 o_color;
layout(location = 0, index = 1) out vec4 o_mask;
#else
layout(location = 0) out vec4 o_color;
#endif

float erf_approx(float x) {
    float s = sign(x); x = abs(x);
    float t = 1.0 / (1.0 + 0.3275911 * x);
    float y = 1.0 - (((((1.061405429*t - 1.453152027)*t + 1.421413741)*t - 0.284496736)*t + 0.254829592)*t) * exp(-x*x);
    return s * y;
}

float eval_shadow_gauss(float dist, float blur, float pxPerDIP) {
    float sigma = max(blur * 0.5, 0.5 / max(pxPerDIP, 1e-4));
    return 0.5 * (1.0 - erf_approx(dist / (sigma * 1.41421356237)));
}

float sd_quad_bezier(vec2 pos, vec2 A, vec2 B, vec2 C) {
    vec2 a = B - A, b = A - 2.0 * B + C, c = a * 2.0, d = A - pos;
    float bb = dot(b, b), ee = dot(C - A, C - A), coord2 = max(dot(A, A), dot(C, C));
    if (bb <= max(ee * 1e-6, coord2 * 1e-11) || bb < 1e-12) {
        float t = (ee > 1e-12) ? clamp(dot(pos - A, C - A) / ee, 0.0, 1.0) : 0.0;
        vec2 dp = (A + (C - A) * t) - pos;
        return length(dp);
    }
    float kk = 1.0 / bb;
    float kx = kk * dot(a, b), ky = kk * (2.0 * dot(a, a) + dot(d, b)) / 3.0, kz = kk * dot(d, a);
    float p = ky - kx * kx, q = kx * (2.0 * kx * kx - 3.0 * ky) + kz, h = q * q + 4.0 * p * p * p;
    float res;
    if (h >= 0.0) {
        h = sqrt(h);
        vec2 x = (vec2(h, -h) - q) * 0.5;
        vec2 uv = sign(x) * pow(abs(x), vec2(1.0 / 3.0));
        float t = clamp(uv.x + uv.y - kx, 0.0, 1.0);
        vec2 v = d + (c + b * t) * t;
        res = dot(v, v);
    } else {
        float z = sqrt(-p), v = acos(clamp(q / (p * z * 2.0), -1.0, 1.0)) / 3.0;
        float m = cos(v), n = sin(v) * 1.732050808;
        vec3 t = clamp(vec3(m + m, -n - m, n - m) * z - kx, 0.0, 1.0);
        vec2 d1 = d + (c + b * t.x) * t.x, d2 = d + (c + b * t.y) * t.y;
        res = min(dot(d1, d1), dot(d2, d2));
    }
    return sqrt(res);
}

bool solve_quad_roots(float y0, float y1, float y2, uint mask, out float t1, out float t2) {
    t1 = 0.0; t2 = 0.0;
    float disc2 = y1 * y1 - y0 * y2;
    if (mask == 3u && disc2 <= 0.0) return false;
    float a = y0 - 2.0 * y1 + y2, b = y0 - y1, c = y0, disc = sqrt(max(disc2, 0.0));
    if (b >= 0.0) {
        float denom = b + disc;
        t1 = (denom > 1e-20) ? clamp(c / denom, 0.0, 1.0) : 0.0;
        t2 = (abs(a) > 1e-20) ? clamp(denom / a, 0.0, 1.0) : t1;
    } else {
        float denom = b - disc;
        t2 = (denom < -1e-20) ? clamp(c / denom, 0.0, 1.0) : 0.0;
        t1 = (abs(a) > 1e-20) ? clamp(denom / a, 0.0, 1.0) : t2;
    }
    return true;
}

float eval_curve_sample(vec2 q, float px_per_unit, bool even_odd, CurveShapeGPU shape) {
    uint h_count = shape.counts & 0xffu, v_count = (shape.counts >> 8u) & 0xffu;
    vec4 bbox = shape.bbox;
    float eb = SLUG_EARLY_BREAK_PAD / max(px_per_unit, 1e-4);
    float w_h = 0.0, min_dh = 1e6, w_v = 0.0, min_dv = 1e6;

    if (h_count > 0u && q.y >= bbox.y - SLUG_BAND_BBOX_EPS && q.y <= bbox.w + SLUG_BAND_BBOX_EPS) {
        int hb = clamp(int(floor((q.y - bbox.y) / max(bbox.w - bbox.y, 1e-6) * float(h_count))), 0, int(h_count) - 1);
        CurveBandGPU band = curveBands[shape.hBandStart + uint(hb)];
        for (uint i = 0u; i < band.count; i++) {
            CurveSegGPU s = curveSegs[curveIndices[band.start + i]];
            vec2 p0 = s.p0 - q, p1 = s.p1 - q, p2 = s.p2 - q;
            if (max(p0.x, max(p1.x, p2.x)) < -eb) break;
            uint code = ((p0.y > 0.0) ? 1u : 0u) | ((p1.y > 0.0) ? 2u : 0u) | ((p2.y > 0.0) ? 4u : 0u);
            uint mask = (0x2E74u >> (code * 2u)) & 3u;
            if (mask == 0u) continue;
            if (min(p0.x, min(p1.x, p2.x)) >= eb) {
                if (mask == 1u) w_h -= 1.0; else if (mask == 2u) w_h += 1.0;
                continue;
            }
            float t1, t2;
            if (!solve_quad_roots(p0.y, p1.y, p2.y, mask, t1, t2)) continue;
            if ((mask & 1u) != 0u) {
                float x1 = (p0.x - 2.0 * p1.x + p2.x) * t1 * t1 - 2.0 * (p0.x - p1.x) * t1 + p0.x;
                w_h -= clamp(0.5 + x1 * px_per_unit, 0.0, 1.0);
                min_dh = min(min_dh, abs(x1) * px_per_unit);
            }
            if ((mask & 2u) != 0u) {
                float x2 = (p0.x - 2.0 * p1.x + p2.x) * t2 * t2 - 2.0 * (p0.x - p1.x) * t2 + p0.x;
                w_h += clamp(0.5 + x2 * px_per_unit, 0.0, 1.0);
                min_dh = min(min_dh, abs(x2) * px_per_unit);
            }
        }
    }

    if (v_count > 0u && q.x >= bbox.x - SLUG_BAND_BBOX_EPS && q.x <= bbox.z + SLUG_BAND_BBOX_EPS) {
        int vb = clamp(int(floor((q.x - bbox.x) / max(bbox.z - bbox.x, 1e-6) * float(v_count))), 0, int(v_count) - 1);
        CurveBandGPU band = curveBands[shape.vBandStart + uint(vb)];
        for (uint i = 0u; i < band.count; i++) {
            CurveSegGPU s = curveSegs[curveIndices[band.start + i]];
            vec2 p0 = s.p0 - q, p1 = s.p1 - q, p2 = s.p2 - q;
            if (max(p0.y, max(p1.y, p2.y)) < -eb) break;
            uint code = ((p0.x > 0.0) ? 1u : 0u) | ((p1.x > 0.0) ? 2u : 0u) | ((p2.x > 0.0) ? 4u : 0u);
            uint mask = (0x2E74u >> (code * 2u)) & 3u;
            if (mask == 0u) continue;
            if (min(p0.y, min(p1.y, p2.y)) >= eb) {
                if (mask == 1u) w_v -= 1.0; else if (mask == 2u) w_v += 1.0;
                continue;
            }
            float t1, t2;
            if (!solve_quad_roots(p0.x, p1.x, p2.x, mask, t1, t2)) continue;
            if ((mask & 1u) != 0u) {
                float y1 = (p0.y - 2.0 * p1.y + p2.y) * t1 * t1 - 2.0 * (p0.y - p1.y) * t1 + p0.y;
                w_v -= clamp(0.5 + y1 * px_per_unit, 0.0, 1.0);
                min_dv = min(min_dv, abs(y1) * px_per_unit);
            }
            if ((mask & 2u) != 0u) {
                float y2 = (p0.y - 2.0 * p1.y + p2.y) * t2 * t2 - 2.0 * (p0.y - p1.y) * t2 + p0.y;
                w_v += clamp(0.5 + y2 * px_per_unit, 0.0, 1.0);
                min_dv = min(min_dv, abs(y2) * px_per_unit);
            }
        }
    }

    float cov_h = even_odd ? (1.0 - abs(mod(abs(w_h), 2.0) - 1.0)) : clamp(abs(w_h), 0.0, 1.0);
    float cov_v = even_odd ? (1.0 - abs(mod(abs(w_v), 2.0) - 1.0)) : clamp(abs(w_v), 0.0, 1.0);
    float wh = clamp(1.0 - max(min_dh - 0.5, 0.0), 0.0, 1.0) + 1e-4;
    float wv = clamp(1.0 - max(min_dv - 0.5, 0.0), 0.0, 1.0) + 1e-4;
    return (cov_h * wh + cov_v * wv) / (wh + wv);
}

float eval_curve_fill_banded(vec2 q, float px_per_unit, bool even_odd, CurveShapeGPU shape) {
    if (px_per_unit >= 1.9) {
        return eval_curve_sample(q, px_per_unit, even_odd, shape);
    }
    float inv = 1.0 / max(px_per_unit, 1e-4);
    float sPx = px_per_unit * 2.0;
    float c0 = eval_curve_sample(q + vec2(-0.125, -0.375) * inv, sPx, even_odd, shape);
    float c1 = eval_curve_sample(q + vec2( 0.375, -0.125) * inv, sPx, even_odd, shape);
    float c2 = eval_curve_sample(q + vec2(-0.375,  0.125) * inv, sPx, even_odd, shape);
    float c3 = eval_curve_sample(q + vec2( 0.125,  0.375) * inv, sPx, even_odd, shape);
    float cov = 0.25 * (c0 + c1 + c2 + c3);
    float minExtPx = min(shape.bbox.z - shape.bbox.x, shape.bbox.w - shape.bbox.y) * px_per_unit;
    if (minExtPx < 36.0 && cov > 0.0 && cov < 1.0) {
        float k = 0.45 * clamp(1.0 - max(minExtPx - 20.0, 0.0) / 16.0, 0.0, 1.0);
        cov = (cov * (k + 1.0)) / (cov * k + 1.0);
    }
    return cov;
}

float eval_clip_chain(vec2 screenDIP, int clipIdx) {
    float cov = 1.0;
    int idx = clipIdx;
    for (int depth = 0; depth < 16 && idx >= 0; depth++) {
        ClipNode cn = clips[idx];
        TransformGPU xf = xforms[cn.xfIdx];
        vec2 lp = xform_inv(xf, screenDIP);
        float pxPerDIP = u.scale / max(xf.invScaleMax, 1e-4);
        vec2 hs = cn.rect.zw * 0.5, p = (lp - cn.rect.xy) - hs;
        float d = ((cn.flags & (CLIP_FLAG_SQUIRCLE | CLIP_FLAG_BEVEL)) == 0u && (cn.flags & CLIP_FLAG_UNIFORM) != 0u)
            ? sd_rounded_box(p, hs, cn.radii.x)
            : sd_rounded_box4_ext(p, hs, cn.radii, (cn.flags & CLIP_FLAG_SQUIRCLE) != 0u, (cn.flags & CLIP_FLAG_BEVEL) != 0u);
        cov *= clamp(0.5 - d * pxPerDIP, 0.0, 1.0);
        if (cov <= 0.001) return 0.0;
        idx = cn.parentIdx;
    }
    return cov;
}

float srgb_to_linear(float c) {
    c = clamp(c, 0.0, 1.0);
    return (c <= 0.04045) ? (c / 12.92) : pow((c + 0.055) / 1.055, 2.4);
}
float linear_to_srgb(float c) {
    c = clamp(c, 0.0, 1.0);
    return (c <= 0.0031308) ? (c * 12.92) : (1.055 * pow(c, 1.0 / 2.4) - 0.055);
}
vec3 linear_to_srgb3(vec3 c) {
    return vec3(linear_to_srgb(c.r), linear_to_srgb(c.g), linear_to_srgb(c.b));
}
float signed_cbrt(float x) { return (x < 0.0) ? -pow(-x, 1.0 / 3.0) : pow(x, 1.0 / 3.0); }

vec4 oklab_to_premul_srgb(float L, float a, float b, float alpha) {
    float l_ = L + 0.3963377774 * a + 0.2158037573 * b;
    float m_ = L - 0.1055613458 * a - 0.0638541728 * b;
    float s_ = L - 0.0894841775 * a - 1.2914855480 * b;
    float l3 = l_ * l_ * l_, m3 = m_ * m_ * m_, s3 = s_ * s_ * s_;
    vec3 lin = clamp(vec3(
        +4.0767416621 * l3 - 3.3077115913 * m3 + 0.2309699292 * s3,
        -1.2684380046 * l3 + 2.6097574011 * m3 - 0.3413193965 * s3,
        -0.0041960863 * l3 - 0.7034186147 * m3 + 1.7076147010 * s3), 0.0, 1.0);
    return vec4(linear_to_srgb3(lin) * alpha, alpha);
}

vec4 mix_grad_colors(vec4 c0, vec4 c1, float frac, bool isOklab, bool isLinear) {
    if (!isOklab && !isLinear) return mix(c0, c1, frac);
    float a = mix(c0.a, c1.a, frac);
    if (a <= 1e-6) return vec4(0.0);
    vec3 rgb0 = (c0.a > 1e-6) ? (c0.rgb / c0.a) : (c1.rgb / max(c1.a, 1e-6));
    vec3 rgb1 = (c1.a > 1e-6) ? (c1.rgb / c1.a) : rgb0;
    float tCol = clamp((frac * c1.a) / a, 0.0, 1.0);
    vec3 lr0 = vec3(srgb_to_linear(rgb0.r), srgb_to_linear(rgb0.g), srgb_to_linear(rgb0.b));
    vec3 lr1 = vec3(srgb_to_linear(rgb1.r), srgb_to_linear(rgb1.g), srgb_to_linear(rgb1.b));
    if (isOklab) {
        vec3 lms0 = vec3(signed_cbrt(dot(lr0, vec3(0.4122214708, 0.5363325363, 0.0514459929))),
                         signed_cbrt(dot(lr0, vec3(0.2119034982, 0.6806995451, 0.1073969566))),
                         signed_cbrt(dot(lr0, vec3(0.0883024619, 0.2817188376, 0.6299787005))));
        vec3 lms1 = vec3(signed_cbrt(dot(lr1, vec3(0.4122214708, 0.5363325363, 0.0514459929))),
                         signed_cbrt(dot(lr1, vec3(0.2119034982, 0.6806995451, 0.1073969566))),
                         signed_cbrt(dot(lr1, vec3(0.0883024619, 0.2817188376, 0.6299787005))));
        vec3 lab0 = vec3(dot(lms0, vec3(0.2104542553, 0.7936177850, -0.0040720468)),
                         dot(lms0, vec3(1.9779984951, -2.4285922050, 0.4505937099)),
                         dot(lms0, vec3(0.0259040371, 0.7827717662, -0.8086757660)));
        vec3 lab1 = vec3(dot(lms1, vec3(0.2104542553, 0.7936177850, -0.0040720468)),
                         dot(lms1, vec3(1.9779984951, -2.4285922050, 0.4505937099)),
                         dot(lms1, vec3(0.0259040371, 0.7827717662, -0.8086757660)));
        vec3 lab = mix(lab0, lab1, tCol);
        return oklab_to_premul_srgb(lab.x, lab.y, lab.z, a);
    }
    return vec4(linear_to_srgb3(mix(lr0, lr1, tCol)) * a, a);
}

vec4 sample_grad_stops(float t, uint stopStart, uint stopCount, bool isOklab) {
    float x = clamp(t, 0.0, 1.0);
    GradientStopGPU prev = gradStops[stopStart];
    vec4 c = prev.color;
    if (x > prev.offset && stopCount > 1u) {
        c = gradStops[stopStart + stopCount - 1u].color;
        for (uint i = 1u; i < min(stopCount, 255u); i++) {
            GradientStopGPU cur = gradStops[stopStart + i];
            if (x <= cur.offset) {
                c = mix(prev.color, cur.color, clamp((x - prev.offset) / max(cur.offset - prev.offset, 1e-5), 0.0, 1.0));
                break;
            }
            prev = cur;
        }
    }
    if (!isOklab) return c;
    return oklab_to_premul_srgb(c.x, c.y, c.z, c.w);
}

vec4 eval_brush_gpu(BrushGPU b, vec2 px) {
    float rawT = 0.0;
    if (b.kind == 1u || b.kind == 4u) {
        vec2 d = b.p1 - b.p0;
        rawT = dot(px - b.p0, d) / max(dot(d, d), 1e-8);
    } else if (b.kind == 2u) {
        float dist = length(px - b.p0), span = b.p1.y - b.p1.x;
        rawT = (abs(span) > 1e-6) ? ((dist - b.p1.x) / span) : ((dist >= b.p1.y) ? 1.0 : 0.0);
    } else if (b.kind == 3u) {
        vec2 d = px - b.p0;
        float a = ((abs(d.x) >= 1e-6 || abs(d.y) >= 1e-6) ? atan(d.y, d.x) : 0.0) - b.p1.x;
        float twoPi = 2.0 * PI;
        a = a - twoPi * floor(a / twoPi);
        rawT = a / ((b.p1.y <= 1e-6) ? twoPi : b.p1.y);
    } else {
        return vec4(b.color0[0], b.color0[1], b.color0[2], b.color0[3]);
    }
    float uVal = rawT;
    if (b.kind != 4u) {
        float s0 = b.stops[0], s1 = (b.stops[0] == 0.0 && b.stops[1] == 0.0) ? 1.0 : b.stops[1], sp = s1 - s0;
        uVal = (abs(sp) > 1e-6) ? ((rawT - s0) / sp) : ((rawT >= s1) ? 1.0 : 0.0);
    }
    uint sp = b.flags & 3u;
    float t = (sp == 1u) ? (uVal - floor(uVal)) : ((sp == 2u) ? (1.0 - abs(uVal - 2.0 * floor(uVal * 0.5) - 1.0)) : clamp(uVal, 0.0, 1.0));
    if ((b.flags & (1u << 4)) != 0u) {
        uint off = (b.flags >> 8u) & 0xFFFFu, cnt = (b.flags >> 24u) & 0xFFu;
        if (cnt > 0u) return sample_grad_stops(t, off, cnt, (b.flags & (1u << 2)) != 0u);
    }
    vec4 c0 = vec4(b.color0[0], b.color0[1], b.color0[2], b.color0[3]);
    vec4 c1 = vec4(b.color1[0], b.color1[1], b.color1[2], b.color1[3]);
    if (b.kind == 4u) {
        float duty = (b.stops[0] > 0.0 && b.stops[0] < 1.0) ? b.stops[0] : 0.5;
        return (t < duty) ? c0 : c1;
    }
    return mix_grad_colors(c0, c1, t, (b.flags & (1u << 2)) != 0u, (b.flags & (1u << 3)) != 0u);
}

vec4 sample_tex_idx(uint slotIdx, vec2 uv, bool nearest) {
    uint idx = min(slotIdx, 95u);
    return nearest ? texture(sampler2D(u_tex[nonuniformEXT(idx)], u_sampNearest), uv)
                   : texture(sampler2D(u_tex[nonuniformEXT(idx)], u_sampLinear), uv);
}

vec4 sample_tex_item(TexMeta meta, vec2 uv, bool nearest) {
    uint t0 = 48u + min(meta.texIdx, 47u);
    if ((meta.flags & (TEX_FLAG_NV12 | TEX_FLAG_I420)) == 0u) {
        vec4 c = sample_tex_idx(t0, uv, nearest);
        return ((meta.flags & TEX_FLAG_A8) != 0u) ? vec4(c.r) : c;
    }
    float yVal = sample_tex_idx(t0, uv, nearest).r;
    float cbVal, crVal;
    if ((meta.flags & TEX_FLAG_I420) != 0u) {
        cbVal = sample_tex_idx(48u + min(meta.uvTexIdx, 47u), uv, nearest).r;
        crVal = sample_tex_idx(48u + min(meta.vTexIdx, 47u), uv, nearest).r;
    } else {
        vec2 uvSamp = sample_tex_idx(48u + min(meta.uvTexIdx, 47u), uv, nearest).rg;
        cbVal = uvSamp.x; crVal = uvSamp.y;
    }
    float y, cb, cr;
    if ((meta.flags & TEX_FLAG_FULL_RANGE) != 0u) {
        y = yVal; cb = cbVal - 0.5; cr = crVal - 0.5;
    } else {
        y = clamp((yVal - 16.0 / 255.0) * (255.0 / 219.0), 0.0, 1.0);
        cb = (cbVal - 128.0 / 255.0) * (255.0 / 224.0);
        cr = (crVal - 128.0 / 255.0) * (255.0 / 224.0);
    }
    vec3 rgb;
    if ((meta.flags & TEX_FLAG_BT601) != 0u) {
        rgb = vec3(y + 1.402 * cr, y - 0.34413629 * cb - 0.71413629 * cr, y + 1.772 * cb);
    } else if ((meta.flags & TEX_FLAG_BT2020) != 0u) {
        rgb = vec3(y + 1.4746 * cr, y - 0.16455313 * cb - 0.57135313 * cr, y + 1.8814 * cb);
    } else {
        rgb = vec3(y + 1.5748 * cr, y - 0.18732427 * cb - 0.46812427 * cr, y + 1.8556 * cb);
    }
    return vec4(clamp(rgb, 0.0, 1.0), 1.0);
}

void main() {
    uint itemIdx = v_rawId & 0xFFFFFu, subIdx = (v_rawId >> 20u) & 0x7FFu;
    Item it = items[itemIdx];
    vec2 screenDIP = (gl_FragCoord.xy / max(u.scale, 1e-4) - vec2(u.dstOffX, u.dstOffY)) + vec2(u.originX, u.originY);
    TransformGPU xf = xforms[it.xfFlags & 0xFFFFu];
    float clipCov = ((v_rawId & 0x80000000u) == 0u && it.clipIdx >= 0) ? eval_clip_chain(screenDIP, it.clipIdx) : 1.0;
    if (clipCov <= 0.001) discard;
    vec2 px = xform_inv(xf, screenDIP);
    float pxPerDIP = u.scale / max(xf.invScaleMax, 1e-4);
    uint flags = it.xfFlags >> 16u, kind = it.kind & 0xFFu, paramID = (it.kind >> 8u) & 0xFFFFu;
    vec4 baseColF = ((flags & FLAG_PARAM_COLOR) != 0u && paramID != 0u) ? params[paramID].color : it.color0;
    vec4 col = vec4(0.0);

    if (kind == KIND_RECT) {
        vec2 hs = it.geom.zw * 0.5, p = (px - it.geom.xy) - hs;
        float d = eval_rect_sdf(p, hs, it.extra0, flags);
        float outerCov = clamp(0.5 - d * pxPerDIP, 0.0, 1.0);
        if (it.param.x > 0.0) {
            float innerCov = clamp(0.5 - (d + it.param.x) * pxPerDIP, 0.0, 1.0);
            uint aux = (it.kind >> 24u) & 0xFFu;
            float ba = (aux == 0u) ? ((baseColF.w > 0.0) ? baseColF.w : clamp(max(it.param.y, max(it.param.z, it.param.w)), 0.0, 1.0))
                                   : ((aux == 1u) ? 0.0 : (float(aux - 1u) / 254.0));
            vec4 borderC = vec4(it.param.yzw, ba);
            if ((flags & FLAG_BORDER_DASHED) != 0u) borderC *= step(0.0, sin((p.x + p.y) * 0.45));
            vec4 borderOverBg = borderC + baseColF * (1.0 - borderC.a);
            col = mix(borderOverBg, baseColF, innerCov) * outerCov;
        } else {
            col = baseColF * outerCov;
        }
    } else if (kind == KIND_GRADIENT) {
        if (paramID != 0u && (flags & FLAG_PARAM_COLOR) == 0u) {
            vec2 hs = it.geom.zw * 0.5, p = (px - it.geom.xy) - hs;
            float cov = clamp(0.5 - eval_rect_sdf(p, hs, it.extra0, flags) * pxPerDIP, 0.0, 1.0);
            col = eval_brush_gpu(brushes[paramID], px) * cov;
        }
    } else if (kind == KIND_SHADOW) {
        vec2 hs = it.geom.zw * 0.5, p = (px - it.geom.xy) - hs;
        bool isInset = (flags & FLAG_INSET_SHADOW) != 0u;
        float blur = max(it.param.x, 0.0), spread = it.param.y, rad = max(it.param.z, 0.0);
        vec2 b = isInset ? max(hs - spread, vec2(0.0)) : max(hs + spread, vec2(0.0));
        bool hasR4 = (flags & FLAG_RADII4_PACKED) != 0u;
        bool sq = (flags & FLAG_SQUIRCLE) != 0u, bv = (flags & FLAG_BEVEL) != 0u;
        bool extR = hasR4 || sq || bv;
        vec4 baseR4 = hasR4 ? unpack_radii4(it.extra0, flags) : vec4(rad);
        vec4 sr = isInset ? max(baseR4 - spread, 0.0) : max(baseR4 + spread * 0.5, 0.0);
        float cov = 0.0;
        if (isInset) {
            float dBox = extR ? sd_rounded_box4_ext(p, hs, baseR4, sq, bv) : sd_rounded_box(p, hs, rad);
            float covOut = clamp(0.5 - dBox * pxPerDIP, 0.0, 1.0);
            if (covOut > 0.0) {
                float dIn = (b.x > 0.0 && b.y > 0.0) ? (extR ? sd_rounded_box4_ext(p, b, sr, sq, bv) : sd_rounded_box(p, b, sr.x)) : max(hs.x, hs.y);
                cov = covOut * (1.0 - eval_shadow_gauss(dIn, blur, pxPerDIP));
            }
        } else if (b.x > 0.0 && b.y > 0.0) {
            float d = extR ? sd_rounded_box4_ext(p, b, sr, sq, bv) : sd_rounded_box(p, b, sr.x);
            cov = eval_shadow_gauss(d, blur, pxPerDIP);
        }
        col = baseColF * cov;
    } else if (kind == KIND_GLYPH || kind == KIND_GLYPH_RUN) {
        vec2 gPos = it.geom.xy, gSize = it.geom.zw;
        vec4 uvRect = it.param;
        uint page = uint(max(it.extra0, 0.0));
        uint aKind = (it.kind >> 24u) & 0xFFu;
        bool isSubpixel = (flags & FLAG_SUBPIXEL) != 0u;
        bool isEmoji = !isSubpixel && (((flags & FLAG_COLOR_EMOJI) != 0u) || (aKind == 2u));
        if (kind == KIND_GLYPH_RUN) {
            uvec2 gi = glyphInsts[floatBitsToUint(it.param.x) + subIdx];
            float dxQ4 = float(bitfieldExtract(int(gi.x), 0, 16));
            float dyQ4 = float(bitfieldExtract(int(gi.x), 16, 16));
            GlyphMetric gm = glyphMetrics[gi.y & 0xFFFFu];
            uint gFlags = gi.y >> 16u;
            float sc = it.param.z > 0.0 ? it.param.z : 1.0;
            gPos = it.geom.xy + vec2(dxQ4, dyQ4) * 0.0625 * sc;
            gSize = vec2(gm.w, gm.h) * sc; uvRect = vec4(gm.u0, gm.v0, gm.du, gm.dv);
            page = (gm.page != 0u || it.extra0 <= 0.0) ? gm.page : uint(it.extra0);
            aKind = gm.atlasKind;
            isSubpixel = (gFlags & FLAG_SUBPIXEL) != 0u;
            isEmoji = !isSubpixel && (((gFlags & FLAG_COLOR_EMOJI) != 0u) || (aKind == 2u));
        }
        vec2 rel = (px - gPos) / max(gSize, vec2(1e-4));
        if (rel.x >= 0.0 && rel.x <= 1.0 && rel.y >= 0.0 && rel.y <= 1.0) {
            vec2 uv = uvRect.xy + rel * uvRect.zw;
            uint pIdx = min(page, 15u) + ((isSubpixel || isEmoji || aKind == 2u) ? 16u : ((aKind == 1u) ? 32u : 0u));
            bool nearest = (flags & FLAG_FILTER_NEAREST) != 0u;
            vec4 s = sample_tex_idx(pIdx, uv, nearest);
            if (isSubpixel) {
#ifdef DUAL_SRC_SUBPIXEL
                vec3 covRGB = max(s.rgb, vec3(0.0)) * clipCov;
                float covA = max(s.a, 0.0) * clipCov;
                if (covRGB.r <= 0.0 && covRGB.g <= 0.0 && covRGB.b <= 0.0 && covA <= 0.0) discard;
                o_color = vec4(baseColF.rgb * covRGB, baseColF.a * covA);
                o_mask  = vec4(baseColF.a * covRGB, baseColF.a * covA);
                return;
#else
                col = baseColF * max(s.a, 0.0);
#endif
            } else {
                col = (isEmoji || aKind == 2u) ? (s * baseColF.a) : (baseColF * max(s.r, 0.0));
            }
        }
    } else if (kind == KIND_IMAGE) {
        vec2 hs = it.geom.zw * 0.5, p = (px - it.geom.xy) - hs;
        float cov = clamp(0.5 - eval_rect_sdf(p, hs, it.extra0, flags) * pxPerDIP, 0.0, 1.0);
        vec2 uv = it.param.xy + clamp((px - it.geom.xy) / max(it.geom.zw, vec2(1e-4)), 0.0, 1.0) * it.param.zw;
        uint packedWord = texSlotMap[paramID >> 1u];
        uint packedSlot = (packedWord >> ((paramID & 1u) * 16u)) & 0xFFFFu;
        uint slot = ((flags & FLAG_EXTERNAL_TEX) != 0u) ? (packedSlot >> 8u) : (packedSlot & 0xFFu);
        if (slot > 0u) {
            col = sample_tex_item(texMetas[min(slot, 63u)], uv, (flags & FLAG_FILTER_NEAREST) != 0u) * baseColF * cov;
        }
    } else if (kind == KIND_BACKDROP) {
        vec2 hs = it.geom.zw * 0.5, p = (px - it.geom.xy) - hs;
        float cov = clamp(0.5 - eval_rect_sdf(p, hs, it.extra0, flags) * pxPerDIP, 0.0, 1.0);
        if (it.param.y != 0.0 || it.param.z != 0.0) {
            vec2 uv = clamp((px - it.geom.xy) / max(it.geom.zw, vec2(1e-4)), 0.0, 1.0);
            vec2 d = it.param.yz;
            float denom = max(abs(d.x) + abs(d.y), 1e-4);
            float t = clamp(dot(uv - 0.5, d) / denom + 0.5, 0.0, 1.0);
            float sf = clamp(it.param.w, 0.0, 1.0);
            float progFrac = clamp((t - sf) / max(1.0 - sf, 1e-4), 0.0, 1.0);
            cov *= smoothstep(0.0, 0.25, progFrac);
        }
        uint aux = (it.kind >> 24u) & 0xFFu;
        uint slot = (aux > 0u && aux < 8u) ? aux : ((paramID > 0u && paramID < 8u) ? paramID : 0u);
        if (slot == 0u && u.backdropCount > 0u) {
            vec3 w0 = xform_fwd(xf, it.geom.xy);
            vec3 w1 = xform_fwd(xf, it.geom.xy + vec2(it.geom.z, 0.0));
            vec3 w2 = xform_fwd(xf, it.geom.xy + vec2(0.0, it.geom.w));
            vec3 w3 = xform_fwd(xf, it.geom.xy + it.geom.zw);
            vec2 p0 = w0.xy / max(w0.z, 1e-4), p1 = w1.xy / max(w1.z, 1e-4);
            vec2 p2 = w2.xy / max(w2.z, 1e-4), p3 = w3.xy / max(w3.z, 1e-4);
            vec2 mn = min(min(p0, p1), min(p2, p3));
            vec2 mx = max(max(p0, p1), max(p2, p3));
            for (int bi = int(min(u.backdropCount, 7u)); bi >= 1; bi--) {
                vec4 r = texMetas[bi].roiRect;
                if (r.x < mx.x && r.x + r.z > mn.x && r.y < mx.y && r.y + r.w > mn.y) { slot = uint(bi); break; }
            }
            if (slot == 0u) slot = min(u.backdropCount, 7u);
        }
        if (slot > 0u) {
            TexMeta tm = texMetas[slot];
            uint texSlot = 48u + min(tm.texIdx, 47u);
            vec2 texSz = max(vec2(textureSize(u_tex[nonuniformEXT(texSlot)], 0)), vec2(1.0));
            vec2 validPx = (tm.uvTexIdx > 0u && tm.vTexIdx > 0u) ? vec2(float(tm.uvTexIdx), float(tm.vTexIdx)) : texSz;
            vec2 norm = clamp((screenDIP - tm.roiRect.xy) / max(tm.roiRect.zw, vec2(1e-4)), 0.0, 1.0);
            vec2 buv = clamp(norm * validPx, vec2(0.5), max(validPx - 0.5, vec2(0.5))) / texSz;
            vec4 bg = sample_tex_idx(texSlot, buv, (flags & FLAG_FILTER_NEAREST) != 0u);
            col = (bg * (1.0 - baseColF.a) + baseColF) * cov;
        }
    } else if (kind == KIND_BEZIER) {
        float d = sd_quad_bezier(px, it.geom.xy, it.geom.zw, it.param.xy);
        col = baseColF * clamp(0.5 - (d - max(it.param.z, 0.0)) * pxPerDIP, 0.0, 1.0);
    } else if (kind == KIND_CURVE) {
        if (baseColF.a <= 0.0 && baseColF.r == 0.0 && baseColF.g == 0.0 && baseColF.b == 0.0) discard;
        CurveShapeGPU sh = curveShapes[floatBitsToUint(it.param.x)];
        col = baseColF * eval_curve_fill_banded(px, pxPerDIP, (flags & FLAG_CURVE_EVENODD) != 0u, sh);
    }

    col *= clipCov;
    if (col.a <= 0.0 && col.r <= 0.0 && col.g <= 0.0 && col.b <= 0.0) discard;
    o_color = col;
#ifdef DUAL_SRC_SUBPIXEL
    o_mask = vec4(col.a);
#endif
}
