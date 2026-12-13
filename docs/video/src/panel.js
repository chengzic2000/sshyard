// Glass panels: a texture (screenshot or canvas) inside a rounded frame with
// a hairline rim, a soft outer glow and a moving sheen.

import * as THREE from 'three';

const vert = /* glsl */ `
varying vec2 vUv;
void main() {
  vUv = uv;
  gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
}`;

const frag = /* glsl */ `
uniform sampler2D map;
uniform vec4 uvRect;
uniform vec2 size;
uniform float margin;
uniform float radius;
uniform float opacity;
uniform float dim;
uniform float sheen;
uniform float glow;
uniform vec3 rimColor;
uniform vec3 glowColor;
uniform float keyWhite;
varying vec2 vUv;

float sdRound(vec2 p, vec2 b, float r) {
  vec2 q = abs(p) - b + r;
  return length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - r;
}

void main() {
  vec2 full = size + 2.0 * margin;
  vec2 p = (vUv - 0.5) * full;
  float d = sdRound(p, size * 0.5, radius);
  float aa = fwidth(d);
  float inside = 1.0 - smoothstep(-aa, aa, d);
  vec2 local = p / size + 0.5;
  vec4 tex = texture2D(map, uvRect.xy + clamp(local, 0.0, 1.0) * uvRect.zw);
  vec3 col = tex.rgb * (1.0 - dim);
  float a = inside;
  if (keyWhite > 0.5) {
    float sat = max(tex.r, max(tex.g, tex.b)) - min(tex.r, min(tex.g, tex.b));
    a *= smoothstep(0.04, 0.45, sat);
  }
  // Hairline rim, brighter along the top edge.
  float rim = 1.0 - smoothstep(0.0, aa * 2.5, abs(d + aa * 1.5));
  float top = 0.55 + 0.45 * smoothstep(-0.5, 0.5, local.y);
  col += rimColor * rim * top * inside;
  // Diagonal sheen sweeping across.
  float band = exp(-pow((local.x * 0.8 + local.y * 0.6 - sheen) * 7.0, 2.0));
  col += vec3(0.6, 0.8, 1.0) * band * 0.18 * inside;
  // Soft outer glow.
  float g = glow * exp(-max(d, 0.0) / (margin * 0.35)) * (1.0 - inside);
  vec3 rgb = col * a + glowColor * g;
  float alpha = max(a, g);
  gl_FragColor = vec4(rgb / max(alpha, 1e-4), alpha * opacity);
}`;

/**
 * width: world width; crop: [x, y, w, h] in image pixels (default whole image).
 * The height follows the crop's aspect ratio unless `height` is given.
 */
export function makePanel(texture, { width = 10, height, crop, radius = 0.22, margin = 0.6, glow = 0.35, rim = '#7fb8ff', glowColor = '#1984FC', keyWhite = false } = {}) {
  const img = texture.image;
  const iw = img.width;
  const ih = img.height;
  const [cx, cy, cw, ch] = crop ?? [0, 0, iw, ih];
  const h = height ?? (width * ch) / cw;
  const uvRect = new THREE.Vector4(cx / iw, 1 - (cy + ch) / ih, cw / iw, ch / ih);
  const mat = new THREE.ShaderMaterial({
    uniforms: {
      map: { value: texture },
      uvRect: { value: uvRect },
      size: { value: new THREE.Vector2(width, h) },
      margin: { value: margin },
      radius: { value: radius },
      opacity: { value: 1 },
      dim: { value: 0 },
      sheen: { value: -2 },
      glow: { value: glow },
      rimColor: { value: new THREE.Color(rim).multiplyScalar(0.55) },
      glowColor: { value: new THREE.Color(glowColor) },
      keyWhite: { value: keyWhite ? 1 : 0 },
    },
    vertexShader: vert,
    fragmentShader: frag,
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
  });
  const mesh = new THREE.Mesh(new THREE.PlaneGeometry(width + 2 * margin, h + 2 * margin), mat);
  mesh.userData.size = new THREE.Vector2(width, h);
  return mesh;
}

export function setPanel(mesh, { opacity, dim, sheen, glow } = {}) {
  const u = mesh.material.uniforms;
  if (opacity !== undefined) u.opacity.value = opacity;
  if (dim !== undefined) u.dim.value = dim;
  if (sheen !== undefined) u.sheen.value = sheen;
  if (glow !== undefined) u.glow.value = glow;
  mesh.visible = u.opacity.value > 0.001;
}
