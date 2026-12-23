#version 460 core
#extension GL_EXT_samplerless_texture_functions : require

#include "layer_common.glsl"

layout(push_constant) uniform PC { GroupOpUniforms g; };

layout(set = 0, binding = 0) uniform texture2D u_srcTex;
layout(set = 0, binding = 1) uniform texture2D u_maskTex;
layout(set = 0, binding = 2) uniform texture2D u_dstTex;
layout(set = 0, binding = 3) uniform sampler u_sampLinear;

layout(location = 0) in vec2 v_atlasPx;
layout(location = 1) in vec2 v_maskPx;
layout(location = 2) in vec2 v_dstPx;
layout(location = 0) out vec4 o_color;

void main() {
    vec4 clampRect = (g.scratchW > 0.0 && g.scratchH > 0.0) ? vec4(0.0, 0.0, g.scratchW, g.scratchH) : g.atlasRect;
    vec4 grp = sample_rect_clamped(u_srcTex, u_sampLinear, clampRect, v_atlasPx);
    float mc = (g.maskMode != 0u) ? eval_mask_cov(sample_rect_clamped(u_maskTex, u_sampLinear, g.maskRect, v_maskPx), g.maskMode) : 1.0;
    vec4 src = apply_color_filter(grp * g.alpha * mc, g.colorFilter);
    if (g.blendMode == 0u) {
        o_color = src;
        return;
    }
    ivec2 dstSz = textureSize(u_dstTex, 0) - ivec2(1);
    ivec2 dp = clamp(ivec2(gl_FragCoord.xy) - ivec2(g.dstOffX, g.dstOffY), ivec2(0), dstSz);
    vec4 dst = texelFetch(u_dstTex, dp, 0);
    o_color = apply_blend_21(src, dst, g.blendMode);
}
