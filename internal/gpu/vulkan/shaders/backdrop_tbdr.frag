#version 460 core
#extension GL_EXT_nonuniform_qualifier : require
#extension GL_EXT_samplerless_texture_functions : require

#include "common.glsl"

layout(push_constant) uniform PC { FrameUniforms u; };

layout(std430, set = 0, binding = 0)  readonly buffer ItemsBuf  { Item items[]; };
layout(std430, set = 0, binding = 2)  readonly buffer XfBuf     { TransformGPU xforms[]; };
layout(std430, set = 0, binding = 3)  readonly buffer ClipBuf   { ClipNode clips[]; };
layout(std430, set = 0, binding = 4)  readonly buffer ParamBuf  { ParamEntry params[]; };
layout(std430, set = 0, binding = 18) readonly buffer TexMetaB  { TexMeta texMetas[]; };

layout(set = 1, binding = 0) uniform texture2D u_tex[96];
layout(set = 1, binding = 1) uniform sampler u_sampLinear;
layout(set = 1, binding = 2) uniform sampler u_sampNearest;

layout(input_attachment_index = 0, set = 2, binding = 0) uniform subpassInput u_in0;
layout(input_attachment_index = 1, set = 2, binding = 1) uniform subpassInput u_in1;
#if TBDR_ATTS >= 3
layout(input_attachment_index = 2, set = 2, binding = 2) uniform subpassInput u_in2;
#endif
#if TBDR_ATTS >= 5
layout(input_attachment_index = 3, set = 2, binding = 3) uniform subpassInput u_in3;
layout(input_attachment_index = 4, set = 2, binding = 4) uniform subpassInput u_in4;
#endif

layout(location = 0) flat in uint v_rawId;
layout(location = 0) out vec4 o_color;

vec4 read_tbdr_slot(uint idx) {
    if (idx == 0u) return subpassLoad(u_in0);
    if (idx == 1u) return subpassLoad(u_in1);
#if TBDR_ATTS >= 3
    if (idx == 2u) return subpassLoad(u_in2);
#endif
#if TBDR_ATTS >= 5
    if (idx == 3u) return subpassLoad(u_in3);
    if (idx == 4u) return subpassLoad(u_in4);
#endif
    return vec4(0.0);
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

vec4 sample_tex_idx(uint slotIdx, vec2 uv, bool nearest) {
    uint idx = min(slotIdx, 95u);
    return nearest ? texture(sampler2D(u_tex[nonuniformEXT(idx)], u_sampNearest), uv)
                   : texture(sampler2D(u_tex[nonuniformEXT(idx)], u_sampLinear), uv);
}

void main() {
    uint itemIdx = v_rawId & 0xFFFFFu;
    Item it = items[itemIdx];
    vec2 screenDIP = (gl_FragCoord.xy / max(u.scale, 1e-4) - vec2(u.dstOffX, u.dstOffY)) + vec2(u.originX, u.originY);
    TransformGPU xf = xforms[it.xfFlags & 0xFFFFu];
    float clipCov = ((v_rawId & 0x80000000u) == 0u && it.clipIdx >= 0) ? eval_clip_chain(screenDIP, it.clipIdx) : 1.0;
    if (clipCov <= 0.001) discard;

    vec2 px = xform_inv(xf, screenDIP);
    float pxPerDIP = u.scale / max(xf.invScaleMax, 1e-4);
    uint flags = it.xfFlags >> 16u, paramID = (it.kind >> 8u) & 0xFFFFu;
    vec4 baseColF = ((flags & FLAG_PARAM_COLOR) != 0u && paramID != 0u) ? params[paramID].color : it.color0;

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
    cov *= clipCov;
    if (cov <= 0.0) discard;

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
    if (slot == 0u) discard;

    TexMeta tm = texMetas[slot];
    uint texSlot = 48u + min(tm.texIdx, 47u);
    vec2 texSz = max(vec2(textureSize(u_tex[nonuniformEXT(texSlot)], 0)), vec2(1.0));
    vec2 validPx = (tm.uvTexIdx > 0u && tm.vTexIdx > 0u) ? vec2(float(tm.uvTexIdx), float(tm.vTexIdx)) : texSz;
    vec2 norm = clamp((screenDIP - tm.roiRect.xy) / max(tm.roiRect.zw, vec2(1e-4)), 0.0, 1.0);
    vec2 buv = clamp(norm * validPx, vec2(0.5), max(validPx - 0.5, vec2(0.5))) / texSz;
    vec4 bg = sample_tex_idx(texSlot, buv, (flags & FLAG_FILTER_NEAREST) != 0u);
    vec4 tainted = bg * (1.0 - baseColF.a) + baseColF;
    vec4 dst = read_tbdr_slot(u.reserved0);
    o_color = mix(dst, tainted, cov);
}
