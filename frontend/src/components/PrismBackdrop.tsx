import { useEffect, useRef } from 'react';
import { getActivePrismPalette, usePrismState } from '../lib/prism-bus';

function hex2rgb(hex: string): [number, number, number] {
  const h = hex.replace('#', '');
  if (h.length !== 6) return [0.23, 0.51, 0.96];
  return [
    parseInt(h.slice(0, 2), 16) / 255,
    parseInt(h.slice(2, 4), 16) / 255,
    parseInt(h.slice(4, 6), 16) / 255,
  ];
}

export interface PrismBackdropProps {
  dark: boolean;
  ambientGlow?: boolean;
  customAccent?: string;
}

/**
 * PRISM OS 实时 WebGL 丝绸焦散光场（自动平滑过渡主题与当前聚焦海报色域；
 * 在无 WebGL / ambientGlow 关闭 / prefers-reduced-motion 时优雅降级为静态 CSS 光晕）。
 */
export function PrismBackdrop({
  dark,
  ambientGlow = true,
  customAccent = '',
}: PrismBackdropProps) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const redrawRef = useRef<(() => void) | null>(null);
  const { palette, shaderGain } = usePrismState();

  const targetRef = useRef({
    a: hex2rgb(palette.a),
    b: hex2rgb(customAccent || palette.b),
    c: hex2rgb(palette.c),
    dark: dark ? 1 : 0,
    gain: ambientGlow ? shaderGain : 0.28,
  });

  useEffect(() => {
    const p = getActivePrismPalette();
    targetRef.current = {
      a: hex2rgb(p.a),
      b: hex2rgb(customAccent || p.b),
      c: hex2rgb(p.c),
      dark: dark ? 1 : 0,
      gain: ambientGlow ? shaderGain : 0.25,
    };
    redrawRef.current?.();
  }, [palette, dark, ambientGlow, shaderGain, customAccent]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const gl = canvas.getContext('webgl', {
      alpha: true,
      antialias: false,
      preserveDrawingBuffer: false,
    });
    if (!gl) return;

    const vs = `attribute vec2 p;void main(){gl_Position=vec4(p,0.0,1.0);}`;
    const fs = `precision mediump float;
      uniform vec2 u_res; uniform float u_t; uniform float u_dark; uniform float u_gain;
      uniform vec3 u_a; uniform vec3 u_b; uniform vec3 u_c;
      float hash(vec2 p){return fract(sin(dot(p,vec2(127.1,311.7)))*43758.5453);}
      float noise(vec2 p){
        vec2 i=floor(p), f=fract(p); vec2 u=f*f*(3.0-2.0*f);
        return mix(mix(hash(i),hash(i+vec2(1,0)),u.x),mix(hash(i+vec2(0,1)),hash(i+vec2(1,1)),u.x),u.y);
      }
      void main(){
        vec2 uv = gl_FragCoord.xy / u_res;
        vec2 p = (gl_FragCoord.xy - 0.5*u_res) / u_res.y;
        float t = u_t * 0.22;
        float n1 = noise(p * 2.2 + vec2(t, -t*0.6));
        float n2 = noise(p * 3.8 - vec2(t*0.7, t*0.9) + n1 * 1.4);
        float fold1 = 0.5 + 0.5 * sin(p.x * 3.4 + p.y * 2.1 + n1 * 3.6 + t * 1.2);
        float fold2 = 0.5 + 0.5 * cos(p.y * 4.2 - p.x * 2.6 + n2 * 3.2 - t * 1.0);
        float caustic = pow(max(0.0, 1.0 - abs(sin((p.x + n2*0.45)*5.2 + t) + cos((p.y + n1*0.45)*4.6 - t*0.8))*0.55), 3.0);

        vec3 base = mix(vec3(0.968, 0.974, 0.992), vec3(0.026, 0.038, 0.080), u_dark);
        vec3 tint = mix(u_a, u_b, smoothstep(0.15, 0.85, uv.x + (n1 - 0.5)*0.35));
        tint = mix(tint, u_c, smoothstep(0.2, 0.9, fold2) * 0.55);

        float silkAmt = mix(0.20, 0.34, u_dark) * u_gain * (0.45 + 0.55 * fold1);
        float causAmt = mix(0.12, 0.26, u_dark) * u_gain * caustic;
        vec3 col = mix(base, tint, clamp(silkAmt, 0.0, 0.72)) + tint * causAmt * mix(0.55, 1.15, u_dark);
        col = mix(col, vec3(1.0), (1.0 - u_dark) * pow(fold1 * fold2, 2.2) * 0.22);
        gl_FragColor = vec4(col, 1.0);
      }`;

    const compile = (type: number, src: string) => {
      const sh = gl.createShader(type);
      if (!sh) return null;
      gl.shaderSource(sh, src);
      gl.compileShader(sh);
      return sh;
    };
    const vsh = compile(gl.VERTEX_SHADER, vs);
    const fsh = compile(gl.FRAGMENT_SHADER, fs);
    if (!vsh || !fsh) return;

    const prog = gl.createProgram();
    if (!prog) return;
    gl.attachShader(prog, vsh);
    gl.attachShader(prog, fsh);
    gl.linkProgram(prog);
    gl.useProgram(prog);

    const buf = gl.createBuffer();
    gl.bindBuffer(gl.ARRAY_BUFFER, buf);
    gl.bufferData(
      gl.ARRAY_BUFFER,
      new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]),
      gl.STATIC_DRAW,
    );
    const loc = gl.getAttribLocation(prog, 'p');
    gl.enableVertexAttribArray(loc);
    gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0);

    const uRes = gl.getUniformLocation(prog, 'u_res');
    const uT = gl.getUniformLocation(prog, 'u_t');
    const uDark = gl.getUniformLocation(prog, 'u_dark');
    const uGain = gl.getUniformLocation(prog, 'u_gain');
    const uA = gl.getUniformLocation(prog, 'u_a');
    const uB = gl.getUniformLocation(prog, 'u_b');
    const uC = gl.getUniformLocation(prog, 'u_c');

    const curr = {
      a: [...targetRef.current.a] as [number, number, number],
      b: [...targetRef.current.b] as [number, number, number],
      c: [...targetRef.current.c] as [number, number, number],
      dark: targetRef.current.dark,
      gain: targetRef.current.gain,
    };

    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    const isHeadless = /HeadlessChrome/i.test(navigator.userAgent);
    const start = performance.now();
    let lastDraw = 0;
    let raf = 0;
    let disposed = false;

    const draw = (now: number) => {
      if (disposed) return;
      if (!isHeadless && now - lastDraw < 30) {
        raf = requestAnimationFrame(draw);
        return;
      }
      lastDraw = now;
      const rect = canvas.getBoundingClientRect();
      const w = Math.max(2, Math.floor(rect.width * 0.55));
      const h = Math.max(2, Math.floor(rect.height * 0.55));
      if (canvas.width !== w || canvas.height !== h) {
        canvas.width = w;
        canvas.height = h;
        gl.viewport(0, 0, w, h);
      }

      const tgt = targetRef.current;
      const k = reduce || isHeadless ? 1.0 : 0.065;
      curr.a[0] += (tgt.a[0] - curr.a[0]) * k;
      curr.a[1] += (tgt.a[1] - curr.a[1]) * k;
      curr.a[2] += (tgt.a[2] - curr.a[2]) * k;
      curr.b[0] += (tgt.b[0] - curr.b[0]) * k;
      curr.b[1] += (tgt.b[1] - curr.b[1]) * k;
      curr.b[2] += (tgt.b[2] - curr.b[2]) * k;
      curr.c[0] += (tgt.c[0] - curr.c[0]) * k;
      curr.c[1] += (tgt.c[1] - curr.c[1]) * k;
      curr.c[2] += (tgt.c[2] - curr.c[2]) * k;
      curr.dark += (tgt.dark - curr.dark) * k;
      curr.gain += (tgt.gain - curr.gain) * k;

      gl.uniform2f(uRes, w, h);
      gl.uniform1f(uT, reduce || isHeadless ? 1.8 : (now - start) / 1000);
      gl.uniform1f(uDark, curr.dark);
      gl.uniform1f(uGain, curr.gain);
      gl.uniform3fv(uA, curr.a);
      gl.uniform3fv(uB, curr.b);
      gl.uniform3fv(uC, curr.c);
      gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);

      if (!reduce && !isHeadless && !document.hidden) {
        raf = requestAnimationFrame(draw);
      }
    };

    const triggerRedraw = () => {
      if (disposed) return;
      cancelAnimationFrame(raf);
      lastDraw = 0;
      raf = requestAnimationFrame(draw);
    };
    redrawRef.current = triggerRedraw;

    const onVisibility = () => {
      if (!document.hidden && !reduce && !isHeadless && !disposed) {
        triggerRedraw();
      }
    };
    document.addEventListener('visibilitychange', onVisibility);
    raf = requestAnimationFrame(draw);

    return () => {
      disposed = true;
      redrawRef.current = null;
      cancelAnimationFrame(raf);
      document.removeEventListener('visibilitychange', onVisibility);
      gl.deleteBuffer(buf);
      gl.deleteProgram(prog);
      gl.deleteShader(vsh);
      gl.deleteShader(fsh);
    };
  }, []);

  return (
    <div className="prism-backdrop" aria-hidden="true">
      <div className="prism-fallback-aura" />
      <canvas ref={canvasRef} className="prism-webgl-canvas" />
    </div>
  );
}
