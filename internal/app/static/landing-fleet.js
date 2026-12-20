// Camera-space positions are in half-frame widths. The baked hulls face
// +Z, with +Y up. Keep depth through projection for the close passes.
const surface = `
  layout(location=0) in vec3 position;
  uniform mat3 basis;
  uniform vec3 center;
  uniform float lengthScale, aspect;
  out vec3 point, local;
  void main() {
    local = position;
    point = center + basis * position * lengthScale;
    gl_Position = vec4(point.xy * vec2(1.,aspect), point.z - .2, point.z);
  }`;

const metal = `
  in vec3 point, local;
  out vec4 color;
  float hash(vec2 p) { return fract(52.982 * fract(dot(p, vec2(.06711,.00584)))); }
  void main() {
    vec3 eye = normalize(-point);
    vec3 n = normalize(cross(dFdx(point),dFdy(point)));
    if (dot(n,eye) < 0.) n = -n;
    vec3 sun = normalize(vec3(.74,.54,.28));
    float key = max(dot(n,sun),0.);
    float glint = pow(max(0.,dot(n,normalize(eye+sun))),18.);
    float rim = pow(1.-abs(dot(n,eye)),3.);
    // The fitting meshes have no UVs. Break up the metal into plates,
    // filtering out small details once they become subpixel.
    vec2 panel = vec2(local.z,local.y+abs(local.x)*.89)*vec2(130.,230.);
    float detail = 1.-smoothstep(.25,1.1,length(fwidth(panel)));
    float plate = hash(floor(panel));
    float copper = smoothstep(.6,.77,hash(floor(panel*vec2(.16,.26))));
    vec3 alloy = mix(vec3(.22,.24,.27),vec3(.31,.17,.105),copper*.71);
    vec3 light = vec3(.016,.021,.03) + max(n.y,0.)*vec3(.056,.081,.11);
    light += alloy*key*vec3(.87,.69,.54) + glint*vec3(.53,.38,.23);
    vec2 seam = smoothstep(vec2(.0),fwidth(panel)*.64,fract(panel));
    light *= .86 + detail*((plate-.5)*.38-.18*(1.-seam.x*seam.y));
    light += rim*(.17+key*.59)*vec3(.75,.8,.87);
    vec2 port = panel*vec2(2.4,1.2);
    float windowLight = step(.935, hash(floor(port))) * step(.72,fract(port.y));
    light += detail*windowLight*vec3(.97,.65,.32);
    color = vec4(light,1.);
  }`;

// One camera move across an inclined disc of systems and jump links.
const chart = `
  layout(location=0) in vec4 system;
  uniform float time, aspect, density;
  out float intensity;
  void main() {
    float a = time*.18, s = sin(a), c = cos(a);
    vec2 p = mat2(c,s,-s,c)*system.xy;
    float zoom = .65 + time*.057 + pow(max(0., time-2.4),3.)*.17;
    float depth = 1.+p.y*.32;
    vec2 plane = vec2(p.x,p.y*(.31+.037*time)+system.z);
    plane.y += plane.x*.21;
    gl_Position = vec4(plane*zoom*vec2(1.,aspect),0.,depth);
    gl_PointSize = clamp(system.w*density*zoom/depth,1.,12.);
    intensity = system.w*.29;
  }`;
const stars = `
  in float intensity;
  uniform bool links;
  out vec4 color;
  void main() {
    float light = links ? .17 : intensity*(1.-smoothstep(.05,.5,length(gl_PointCoord-.5)));
    color = vec4(mix(vec3(.49,.76,1.),vec3(1.,.79,.53),intensity)*light,0.);
  }`;

// Additive billboards for the drive cores, their anamorphic flares
// and the brief streak along each ship's projected warp vector.
const quad = `
  uniform vec2 origin, axis;
  uniform float width, aspect;
  out vec2 uv;
  void main() {
    uv = vec2((gl_VertexID & 1)*2-1,(gl_VertexID >> 1)*2-1);
    vec2 normal = normalize(vec2(-axis.y,axis.x));
    vec2 p = origin + axis*uv.x + normal*width*uv.y;
    gl_Position = vec4(p*vec2(1.,aspect),0.,1.);
  }`;
const bloom = `
  in vec2 uv;
  uniform vec3 tint;
  uniform bool streak;
  out vec4 color;
  void main() {
    float d = length(uv);
    float light = exp(-d*5.) + 2.*exp(-d*d*260.);
    light += .78*exp(-abs(uv.y)*96.-abs(uv.x)*3.);
    if (streak) light = exp(-abs(uv.y)*6.)*(1.-uv.x*uv.x);
    color = vec4(tint*light,0.);
  }`;

// Hull, start x/y, apparent length, depth, drift, roll, departure time.
// The two foreground Lokis overtake the camera on different sides.
const formation = [
  ["hel", -.04, .015, 1.22, 3, .17, -.06, 23.38],
  ["loki", -1.55, -.39, .65, 1, 2.06, .24, 22.5],
  ["loki", -1.93, .3, .44, 1.3, 1.98, -.28, 21.8],
  ["tempest", .46, -.23, .16, 3.6, .24, .06, 22.86],
  ["tempest", -.76, .19, .135, 4.2, .23, -.17, 21.3],
  ["hurricane", -.72, -.32, .22, 2.2, .46, -.18, 22.23],
  ["hurricane", .42, .32, .135, 4, .24, .19, 21.13],
  ["loki", .73, -.07, .105, 4.1, .17, -.2, 21.5],
  ["loki", -.21, .23, .085, 4.6, .31, .13, 22.66],
  ["hurricane", -.89, -.16, .108, 4.8, .29, .26, 21.94],
  ["loki", -.94, .08, .064, 5.2, .28, -.1, 21.64],
  ["loki", .35, -.31, .078, 5, .18, .2, 21.06],
  ["hurricane", .6, .27, .068, 5, .3, -.1, 22.42]
];

const drives = {
  hel: [[-.104, .01, -.35], [.104, .01, -.35], [-.026, -.007, -.444], [.026, -.007, -.444]],
  loki: [[-.065, -.014, -.487], [.065, -.014, -.487]],
  tempest: [[0, .015, -.47]],
  hurricane: [[-.053, 0, -.412], [.053, 0, -.412]]
};

function systems() {
  const points = [], links = [];
  let seed = 142;
  function random() {
    seed = seed * 16807 % 2147483647;
    return seed / 2147483647;
  }
  for (let i = 0; i < 17000; i++) {
    const radius = 1.94 * random() ** 1.5;
    const a = i*2.0944 + radius*2.6 + (random()+random()-1)*1.6;
    const x = radius*Math.cos(a), y = radius*Math.sin(a);
    const z = (random()+random()-1)*.135;
    points.push(x,y,z,.55+random()**6*2.9);
    if (i % 32) continue;
    let p = [x,y,z,3];
    for (let j = 0; j < 4; j++) {
      const q = [p[0]+random()*.17-.085,p[1]+random()*.17-.085,p[2]+random()*.07-.035,3];
      links.push(...p,...q);
      points.push(...q);
      p = q;
    }
  }
  return {points, links};
}

export function createFleet(canvas) {
  const gl = canvas.getContext("webgl2", {alpha:true, antialias:true, powerPreference:"low-power"});
  if (!gl || gl.isContextLost()) throw new Error("WebGL unavailable");
  const buffers = [], programs = [], hulls = {};
  function program(vs, fs, uniforms) {
    const handle = gl.createProgram();
    programs.push(handle);
    for (const [type,src] of [[gl.VERTEX_SHADER,vs],[gl.FRAGMENT_SHADER,fs]]) {
      const shader = gl.createShader(type);
      gl.shaderSource(shader, "#version 300 es\nprecision highp float;\n"+src);
      gl.compileShader(shader);
      gl.attachShader(handle,shader);
      gl.deleteShader(shader);
    }
    gl.linkProgram(handle);
    if (!gl.getProgramParameter(handle,gl.LINK_STATUS)) throw new Error(gl.getProgramInfoLog(handle));
    const p = {handle};
    for (const key of uniforms.split(" ")) p[key] = gl.getUniformLocation(handle,key);
    return p;
  }
  function buffer(data, target = gl.ARRAY_BUFFER) {
    const b = gl.createBuffer();
    buffers.push(b);
    gl.bindBuffer(target,b);
    gl.bufferData(target,data,gl.STATIC_DRAW);
    return b;
  }
  const map = program(chart,stars,"aspect density time links");
  const ship = program(surface,metal,"aspect basis center lengthScale");
  const glow = program(quad,bloom,"aspect origin axis width tint streak");
  const {points,links} = systems();
  const dots = buffer(new Float32Array(points)), routes = buffer(new Float32Array(links));
  let aspect, density;
  function bind(b,n) {
    gl.bindBuffer(gl.ARRAY_BUFFER,b);
    gl.enableVertexAttribArray(0);
    gl.vertexAttribPointer(0,n,gl.FLOAT,false,0,0);
  }
  function use(p) {
    gl.useProgram(p.handle);
    gl.uniform1f(p.aspect,aspect);
  }
  function shine(x,y,dx,dy,width,light,line = false) {
    gl.uniform2f(glow.origin,x,y);
    gl.uniform2f(glow.axis,dx,dy);
    gl.uniform1f(glow.width,width);
    gl.uniform3f(glow.tint,.34*light,.68*light,light);
    gl.uniform1i(glow.streak,line);
    gl.drawArrays(gl.TRIANGLE_STRIP,0,4);
  }

  function drawShip(row, t) {
    const [name,x,y,size,z,drift,roll,leave] = row;
    const age = t - leave;
    if (age > 1.12) return;
    const progress = (t-4)/20;
    const portrait = 1.5/aspect;
    const cx = x + drift*progress;
    const cy = (y + progress*(drift*.093-.024))*portrait;
    const tx = .68, ty = .235*portrait;
    const distance = Math.max(0,age)**4*165;
    const depth = z*(1+distance);
    const center = [z*(cx+distance*tx),z*(cy+distance*ty),depth];
    const scale = size*z*(1.09-.23*progress);
    const yaw = 1.24-.75*progress;
    const pitch = (.32-.14*progress)*Math.min(1,2/aspect);
    const a = Math.sin(yaw), b = Math.cos(yaw);
    const c = Math.cos(pitch), s = Math.sin(pitch);
    const r = Math.sin(roll), u = Math.cos(roll);
    // Local roll, then yaw and pitch into the tracking camera.
    const basis = [
      b*u, c*r-a*s*u, -a*c*u-s*r,
      -b*r, c*u+a*s*r, a*c*r-s*u,
      a, b*s, b*c
    ];
    const mesh = hulls[name];
    gl.disable(gl.BLEND);
    gl.enable(gl.DEPTH_TEST);
    use(ship);
    gl.uniformMatrix3fv(ship.basis,false,basis);
    gl.uniform3fv(ship.center,center);
    gl.uniform1f(ship.lengthScale,scale);
    bind(mesh.vertex,3);
    gl.bindBuffer(gl.ELEMENT_ARRAY_BUFFER,mesh.index);
    gl.drawElements(gl.TRIANGLES,mesh.count,gl.UNSIGNED_INT,0);

    gl.disable(gl.DEPTH_TEST);
    gl.enable(gl.BLEND);
    use(glow);
    const charge = Math.max(0, Math.min(1,1+age*1.4));
    for (const [ix,iy,iz] of drives[name]) {
      const project = i => center[i]+scale*(ix*basis[i]+iy*basis[i+3]+iz*basis[i+6]);
      const d = project(2);
      const radius = (name === "hel" ? .074 : .128)*scale/d*(1+charge);
      shine(project(0)/d,project(1)/d,radius*1.6,0,radius,1.06+charge);
    }
    if (age > 0) {
      const head = 1-1/(1+distance);
      const tail = 1-1/(1+Math.max(0,age-.26)**4*56);
      const dx = tx-cx, dy = ty-cy;
      const flash = Math.sin(Math.PI*Math.min(1,age/.94));
      const w = name === "hel" ? .024 : .008;
      shine(cx+dx*head,cy+dy*head,w*22,0,w*7,flash*2);
      const mid = (head+tail)*.5, span = (head-tail)*.5;
      shine(cx+dx*mid,cy+dy*mid,dx*span,dy*span,w,flash*2.2,true);
    }
  }

  return {
    ready: false,
    upload(models) {
      for (const [name,{pos,idx}] of models) {
        // Normalize a copy so replay never modifies FitHolo's cache.
        let min = Infinity, max = -Infinity;
        for (let i=2; i<pos.length; i+=3) {
          min = Math.min(min,pos[i]);
          max = Math.max(max,pos[i]);
        }
        const normalized = pos.map((v,i) => (v-(i%3 === 2 ? (min+max)/2 : 0))/(max-min));
        hulls[name] = {vertex: buffer(normalized), index: buffer(new Uint32Array(idx),gl.ELEMENT_ARRAY_BUFFER), count: idx.length};
      }
      this.ready = true;
    },
    draw(t) {
      const w = canvas.clientWidth, h = canvas.clientHeight;
      if (!w || !h) return;
      density = Math.min(devicePixelRatio,2,Math.sqrt(2100000/(w*h)));
      aspect = w/h;
      if (canvas.width !== Math.round(w*density) || canvas.height !== Math.round(h*density)) {
        canvas.width = Math.round(w*density);
        canvas.height = Math.round(h*density);
        gl.viewport(0,0,canvas.width,canvas.height);
      }
      gl.clear(gl.COLOR_BUFFER_BIT | gl.DEPTH_BUFFER_BIT);
      gl.blendFunc(gl.ONE,gl.ONE);
      gl.enable(gl.BLEND);
      gl.disable(gl.DEPTH_TEST);
      if (t < 4) {
        use(map);
        gl.uniform1f(map.time,t);
        gl.uniform1f(map.density,density);
        gl.uniform1i(map.links,1);
        bind(routes,4);
        gl.drawArrays(gl.LINES,0,links.length/4);
        gl.uniform1i(map.links,0);
        bind(dots,4);
        gl.drawArrays(gl.POINTS,0,points.length/4);
        use(glow);
        shine(0,0,.7+t*.1,0,.24,.48);
      } else {
        shine(.68,.235*1.5/aspect,.49,0,.24,.39);
        for (const row of formation) drawShip(row,t);
      }
      // Bloom through the core as the chart gives way to real space.
      const cross = Math.max(0,1-Math.abs(t-4)/.85);
      if (cross) shine(0,0,3.2,0,2.8/aspect,cross**3*4);
    },
    dispose() {
      for (const b of buffers) gl.deleteBuffer(b);
      for (const p of programs) gl.deleteProgram(p);
    }
  };
}
