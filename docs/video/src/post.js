// Post-processing: scene → bloom → HUD text on top → sRGB output → a final
// lens pass (aberration, zoom blur, glitch, vignette, grain, flash, fade).

import * as THREE from 'three';
import { EffectComposer } from 'three/addons/postprocessing/EffectComposer.js';
import { RenderPass } from 'three/addons/postprocessing/RenderPass.js';
import { UnrealBloomPass } from 'three/addons/postprocessing/UnrealBloomPass.js';
import { ShaderPass } from 'three/addons/postprocessing/ShaderPass.js';
import { OutputPass } from 'three/addons/postprocessing/OutputPass.js';

const LensShader = {
  uniforms: {
    tDiffuse: { value: null },
    uTime: { value: 0 },
    uRes: { value: new THREE.Vector2(1920, 1080) },
    uAberr: { value: 0.002 },
    uZoom: { value: 0 },
    uGlitch: { value: 0 },
    uVignette: { value: 0.55 },
    uGrain: { value: 0.035 },
    uFlash: { value: 0 },
    uFade: { value: 0 },
  },
  vertexShader: /* glsl */ `
    varying vec2 vUv;
    void main() { vUv = uv; gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0); }`,
  fragmentShader: /* glsl */ `
    uniform sampler2D tDiffuse;
    uniform float uTime, uAberr, uZoom, uGlitch, uVignette, uGrain, uFlash, uFade;
    uniform vec2 uRes;
    varying vec2 vUv;
    float hash(vec2 p) { return fract(sin(dot(p, vec2(12.9898, 78.233))) * 43758.5453); }
    vec3 sampleRGB(vec2 uv, vec2 dir, float ab) {
      return vec3(
        texture2D(tDiffuse, uv + dir * ab).r,
        texture2D(tDiffuse, uv).g,
        texture2D(tDiffuse, uv - dir * ab).b);
    }
    void main() {
      vec2 uv = vUv;
      float frame = floor(uTime * 60.0);
      float gstep = floor(uTime * 24.0);
      if (uGlitch > 0.0) {
        float row = floor(uv.y * 22.0 + hash(vec2(gstep, 3.0)) * 4.0);
        float h = hash(vec2(row, gstep));
        if (h < uGlitch * 0.55) uv.x += (hash(vec2(row, gstep + 9.0)) - 0.5) * 0.18 * uGlitch;
        float band = step(0.92, hash(vec2(floor(uv.y * 90.0), gstep)));
        uv.x += band * 0.02 * uGlitch;
      }
      vec2 dir = uv - 0.5;
      float ab = uAberr * (0.35 + 1.6 * dot(dir, dir)) + uGlitch * 0.012;
      vec3 col = vec3(0.0);
      const int N = 10;
      for (int i = 0; i < N; i++) {
        float s = 1.0 - uZoom * float(i) / float(N);
        col += sampleRGB(0.5 + dir * s, dir, ab);
      }
      col /= float(N);
      if (uGlitch > 0.0) {
        col *= 1.0 - 0.18 * uGlitch * step(0.5, fract(uv.y * uRes.y * 0.5));
      }
      float v = smoothstep(1.05, 0.2, length(dir * vec2(1.0, 0.75)));
      col *= mix(1.0, v, uVignette);
      col = col * (1.0 + uFlash * 2.5) + vec3(0.45, 0.68, 1.0) * uFlash * 0.45;
      col += (hash(vUv * uRes + frame * 1.37) - 0.5) * uGrain;
      col *= 1.0 - uFade;
      gl_FragColor = vec4(col, 1.0);
    }`,
};

export function createPost(renderer, hudScene, hudCamera) {
  const rt = new THREE.WebGLRenderTarget(1920, 1080, { type: THREE.HalfFloatType, samples: 4 });
  const composer = new EffectComposer(renderer, rt);
  composer.setPixelRatio(1);
  composer.setSize(1920, 1080);
  const render = new RenderPass(new THREE.Scene(), new THREE.PerspectiveCamera());
  const bloom = new UnrealBloomPass(new THREE.Vector2(1920, 1080), 0.9, 0.55, 0.7);
  const hud = new RenderPass(hudScene, hudCamera);
  hud.clear = false;
  hud.clearDepth = true;
  const output = new OutputPass();
  const lens = new ShaderPass(LensShader);
  composer.addPass(render);
  composer.addPass(bloom);
  composer.addPass(hud);
  composer.addPass(output);
  composer.addPass(lens);
  return { composer, render, bloom, lens: lens.uniforms };
}
