// SDE 3857798, gate-connected systems sorted by ID. X/Z/Y in light years,
// undirected gate pairs, then bright centres from the 2048px landing tile.
const gateCount = 6991;
const focus = 141; // Jita, 30000142
const vertex = `#version 300 es
  layout(location=0) in vec4 star;
  uniform float density;
  uniform vec2 viewport;
  out vec2 screen;
  uniform int layer;
  out float light;
  void main() {
    screen = vec2(0.);
    light = star.w;
    if (layer == -1) {
      screen = vec2(gl_VertexID == 1 ? 3. : -1.,gl_VertexID == 2 ? 3. : -1.);
      gl_Position = vec4(screen,0.,1.);
      return;
    }
    gl_Position = vec4(star.xy,0.,1.);
    if (layer > 0) {
      // Expand each star into two triangles. Keep the glow independent
      // of the driver's point size limits and point coordinates.
      screen = vec2(gl_VertexID & 1, gl_VertexID >> 1)*2.-1.;
      float diameter = layer == 3 ? 35. : layer == 1 ? 17. : 5.;
      gl_Position.xy += screen*max(2.,diameter*density*star.z)/viewport;
    }
  }`;
const fragment = `#version 300 es
  precision highp float;
  precision highp int;
  uniform int layer;
  uniform float haze, reveal;
  uniform vec4 crop;
  uniform vec2 focusPixel;
  uniform float ignition;
  in vec2 screen;
  in float light;
  out vec4 color;
  void main() {
    if (layer == -1) {
      // Uncover the actual page underneath. Let its faint dust show
      // first, then expose the bright sunrise and finally the planet.
      vec2 pixel = crop.xy + (.5+.5*screen*vec2(1.,-1.))*crop.zw;
      float radius = distance(pixel,vec2(2276.,812.));
      float limb = 1.-smoothstep(830.,1240.,radius);
      float delay = .32*limb;
      float opacity = 1.-smoothstep(delay,.75+.25*limb,reveal);
      // The focal star opens into the wallpaper's horizontal sunbeam.
      // Fade the added light away as the underlying sun takes over.
      vec2 d = (pixel-focusPixel)/max(1.,crop.z);
      float radius2 = dot(d,d);
      float bloom = .46*exp(-radius2*1300.)+.14*exp(-radius2*58.);
      float beam = .43*exp(-abs(d.y)*670.-abs(d.x)*10.);
      vec3 glow = vec3(1.,.46,.14)*(bloom+beam)*ignition;
      color = vec4((vec3(.018,.009,.006)+glow)*opacity,opacity);
      return;
    }
    const vec3 amber = vec3(1.,.39,.115);
    vec3 rgb = amber*.125;
    if (layer != 0) {
      float r = dot(screen,screen);
      if (layer == 3) rgb = amber*.026*haze*exp(-5.*r);
      else if (layer == 1) rgb = amber*.104*exp(-5.*r);
      else rgb = amber*.48*exp(-4.*r) + vec3(.78,.46,.22)*exp(-12.*r);
    }
    // Add coverage with the light. The canvas is premultiplied, so
    // even over a fully revealed sky no channel can exceed alpha.
    vec3 emission = rgb*light;
    color = vec4(emission,emission.r);
  }`;

function ease(a,b,x) {
  const u = Math.min(1,Math.max(0,(x-a)/(b-a)));
  return u*u*(3-2*u);
}

export function createMap(canvas,data) {
  const count = new Uint32Array(data,0,1)[0];
  const xyz = new Float32Array(data,4,count*3);
  const offset = 4 + count*12;
  const gates = new Uint16Array(data,offset,gateCount*2);
  const tile = new Uint16Array(data,offset+gateCount*4);
  const degree = new Uint8Array(count);
  for (const i of gates) degree[i]++;
  const distant = tile.length/2;
  const stars = new Float32Array((count+distant)*4);
  const target = new Float32Array(count*2);
  const gl = canvas.getContext("webgl2",{alpha:true,depth:false,antialias:true});
  if (!gl) throw new Error("Map unavailable");
  const program = gl.createProgram();
  for (const [type,source] of [[gl.VERTEX_SHADER,vertex],[gl.FRAGMENT_SHADER,fragment]]) {
    const shader = gl.createShader(type);
    gl.shaderSource(shader,source);
    gl.compileShader(shader);
    gl.attachShader(program,shader);
    gl.deleteShader(shader);
  }
  gl.linkProgram(program);
  if (!gl.getProgramParameter(program,gl.LINK_STATUS)) throw new Error(gl.getProgramInfoLog(program));
  gl.useProgram(program);
  const layer = gl.getUniformLocation(program,"layer");
  const reveal = gl.getUniformLocation(program,"reveal");
  const focusPixel = gl.getUniformLocation(program,"focusPixel");
  const ignition = gl.getUniformLocation(program,"ignition");
  const crop = gl.getUniformLocation(program,"crop");
  const haze = gl.getUniformLocation(program,"haze");
  const pixels = gl.getUniformLocation(program,"density");
  const viewport = gl.getUniformLocation(program,"viewport");
  const dots = gl.createBuffer(), routes = gl.createBuffer();
  gl.bindBuffer(gl.ELEMENT_ARRAY_BUFFER,routes);
  gl.bufferData(gl.ELEMENT_ARRAY_BUFFER,gates,gl.STATIC_DRAW);
  gl.bindBuffer(gl.ARRAY_BUFFER,dots);
  gl.bufferData(gl.ARRAY_BUFFER,stars.byteLength,gl.DYNAMIC_DRAW);
  gl.enableVertexAttribArray(0);
  gl.vertexAttribPointer(0,4,gl.FLOAT,false,0,0);
  gl.enable(gl.BLEND);
  gl.blendFunc(gl.ONE,gl.ONE);

  let width, height, scale, sunX, sunY, cover, band;
  // The final projection also drives the one-time nearest-star assignment.
  function project(move) {
    const angle = -.35 + move*.69;
    const c = Math.cos(angle), s = Math.sin(angle);
    const tilt = .21 + .80*move;
    const ct = Math.cos(tilt), st = Math.sin(tilt);
    const zoom = scale*Math.exp(.32*move + 1.76*ease(.25,1,move));
    const pan = ease(.08,.96,move);
    const x0 = -8 + (xyz[focus*3]+8)*pan;
    const y0 = xyz[focus*3+1]*pan;
    const z0 = xyz[focus*3+2]*pan;
    for (let i=0;i<count;i++) {
      const x = xyz[3*i]-x0, y = xyz[3*i+1]-y0, z = xyz[3*i+2]-z0;
      const along = s*x+c*y;
      const depth = 1+(along*ct-z*st)/152;
      const u = (c*x-s*y)*zoom/depth;
      stars[i*4] = width*.5 + (sunX-width*.5)*pan + u;
      stars[i*4+1] = height*.49 + (sunY-height*.49)*pan - (along*st+z*ct)*zoom/depth - u*.14;
      stars[i*4+2] = (.54+.087*degree[i])/depth;
    }
  }

  function resize(w,h) {
    width=w;
    height=h;
    const density = Math.min(devicePixelRatio,Math.sqrt(6480000/(w*h)));
    canvas.width = Math.round(w*density);
    canvas.height = Math.round(h*density);
    gl.viewport(0,0,canvas.width,canvas.height);
    gl.uniform2f(viewport,canvas.width,canvas.height);
    scale = Math.min(w/129,h/84);
    // Match the projected area per system at the 1280x720 reference
    // size. Fixed-size stars leave a progressively darker map as it grows.
    const reference = Math.min(1280/129,720/84);
    const pointScale = scale < reference ? Math.max(.45,Math.min(1,scale/8)) : scale/reference;
    gl.uniform1f(pixels,density*pointScale);
    // Match the wallpaper's cover sizing and 66.67% horizontal anchor.
    band = parseFloat(getComputedStyle(document.body,"::before").height) || h;
    cover = Math.max(w/2000,band/1600);
    gl.uniform4f(crop,(2000-w/cover)*2/3,(1600-band/cover)/2,w/cover,h/cover);
    sunX = w*2/3;
    sunY = band*.5-10*cover;
    project(1);
    target.fill(-1);
    target[2*focus] = sunX;
    target[2*focus+1] = sunY;
    const reach = Math.min(w,h)*.16;
    for (let x=0;x<w;x+=2048) for (let y=0;y<h;y+=2048) {
      for (let j=0;j<tile.length;j+=2) {
        const tx=x+tile[j]+.5, ty=y+tile[j+1]+.5;
        if (tx>=w || ty>=h) continue;
        let best=reach*reach, match=-1;
        for (let i=0;i<count;i++) {
          if (target[2*i]>=0) continue;
          const dx=stars[i*4]-tx, dy=stars[i*4+1]-ty;
          const distance=dx*dx+dy*dy;
          if (distance<best) { best=distance; match=i; }
        }
        if (match<0) continue;
        target[2*match]=tx;
        target[2*match+1]=ty;
      }
    }
  }

  return {
    draw(t) {
      const w=canvas.clientWidth, h=canvas.clientHeight;
      if (!w || !h) return;
      if (w!==width || h!==height) resize(w,h);
      // Spend the opening on the whole map and coast to rest at the sun.
      const move = .32*ease(-1.2,4.9,t)+.68*ease(2.2,6.7,t);
      const settle = ease(4.55,6.36,t);
      const progress = Math.min(1,Math.max(0,(t-3.55)/3.25));
      const fade = 1-ease(5.45,6.8,t);
      project(move);
      for (let i=0;i<count;i++) {
        const k=i*4;
        const lock=target[2*i]>=0;
        const blend=lock ? settle : 0;
        stars[k] = 2*(stars[k]*(1-blend)+target[2*i]*blend)/w-1;
        stars[k+1] = 1-2*(stars[k+1]*(1-blend)+target[2*i+1]*blend)/h;
        stars[k+2] *= 1+.48*move;
        stars[k+3] = (.54+.075*degree[i])*(lock ? fade : 1-ease(3.98,6.12,t));
      }
      stars[4*focus+2] += 2.4*ease(3.8,5.85,t);
      stars[4*focus+3] = 1.18*(1-ease(5.08,6.44,t));
      const veil=1-ease(3.55,6.35,t);
      // The tile also supplies a distant field with less parallax than
      // the chart. Keep its lights separate from the connected systems.
      for (let i=0;i<distant;i++) {
        const k=(count+i)*4;
        const span=1.14+move*.16;
        stars[k]=(tile[i*2]/1024-1)*span-.12*move;
        stars[k+1]=(1-tile[i*2+1]/1024)*span+.04*move;
        stars[k+2]=.41+.11*(i%4);
        const pulse = 1+.23*Math.sin(i*2.4+t*(.57+.08*(i%8)));
        stars[k+3]=(.11+.06*(i%5))*pulse*veil;
      }
      const x=stars[4*focus], y=stars[4*focus+1];
      gl.uniform2f(focusPixel, (2000-w/cover)*2/3+(1+x)*.5*w/cover,
        (1600-band/cover)/2+(1-y)*.5*h/cover);
      gl.uniform1f(ignition,ease(3.22,5.35,t)*(1-ease(5.35,6.45,t)));
      gl.uniform1f(reveal,progress);
      gl.uniform1f(haze,1-ease(2.92,4.75,t));
      gl.bufferSubData(gl.ARRAY_BUFFER,0,stars);
      gl.disable(gl.BLEND);
      gl.uniform1i(layer,-1);
      gl.drawArrays(gl.TRIANGLES,0,3);
      gl.enable(gl.BLEND);
      if (t<4.48) {
        gl.uniform1i(layer,0);
        gl.blendColor(0,0,0,1-ease(3.15,4.48,t));
        gl.blendFunc(gl.CONSTANT_ALPHA,gl.ONE);
        gl.drawElements(gl.LINES,gates.length,gl.UNSIGNED_SHORT,0);
        gl.blendFunc(gl.ONE,gl.ONE);
      }
      gl.vertexAttribDivisor(0,1);
      for (let i=1;i<=(t<4.3 ? 3 : 2);i++) {
        gl.uniform1i(layer,i);
        gl.drawArraysInstanced(gl.TRIANGLE_STRIP,0,4,i===2 ? count+distant : count);
      }
      gl.vertexAttribDivisor(0,0);
    },
    dispose() {
      gl.deleteBuffer(dots);
      gl.deleteBuffer(routes);
      gl.deleteProgram(program);
    }
  };
}
