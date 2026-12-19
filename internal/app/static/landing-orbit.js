// Native pixels [4320,6400) of the 6400 x 5120 sunrise master.
// The sun, limb and crop use the 2000 x 1600 wallpaper coordinate system.
export const surface = "/static/landing-surface.webp?v=d20bbf8a33814cbc";

const projection = `#version 300 es
  uniform vec4 crop;
  const vec2 center = vec2(2276., 812.);
  vec4 project(vec2 p) {
    return vec4(((p - crop.xy) / crop.zw - .5) * vec2(2., -2.), 0., 1.);
  }
`;

const planetVertex = projection + `
  layout(location=0) in vec3 sphere;
  uniform vec2 spin, tilt;
  out vec3 normal;
  out float sphereDepth;
  out vec2 material, pixel;
  void main() {
    sphereDepth = sphere.z;
    normal = sphere;
    normal.xz = mat2(spin.x, spin.y, -spin.y, spin.x) * sphere.xz;
    normal.yz = mat2(tilt.x, tilt.y, -tilt.y, tilt.x) * normal.yz;
    pixel = center + 907. * normal.xy;
    material = (center + 907. * sphere.xy - vec2(1350., 0.)) / vec2(650., 1600.);
    gl_Position = project(pixel);
  }`;

const planetFragment = `#version 300 es
  precision highp float;
  uniform sampler2D sky, terrain;
  uniform vec3 sun;
  uniform float opacity, dawn;
  in vec3 normal;
  in float sphereDepth;
  in vec2 material, pixel;
  out vec4 color;
  void main() {
    float altitude = dot(normal, sun);
    float day = smoothstep(-.18, .13, altitude);
    float night = 1. - smoothstep(-.24, .02, altitude);
    // Separate fine emission from diffuse relief. The broad exposure
    // belongs to the sun, so it stays in world space as the mesh turns.
    vec3 albedo = texture(terrain, material).rgb;
    vec3 local = textureLod(terrain, material, 5.).rgb;
    vec3 detail = albedo - local;
    float cities = smoothstep(.045, .21, detail.g) * smoothstep(.09, .27, albedo.r);
    vec3 light = textureLod(sky, pixel / vec2(2000.,1600.), 4.).rgb;
    vec3 diffuse = light * (.90 + .16 * day) + detail * (1. - cities);
    diffuse += vec3(.19,.054,.014) * day * (1. + .35 * dawn);
    vec3 emission = cities * night * (max(detail, vec3(0.)) + vec3(.18,.10,.038));
    // Keep the photographed grazing rays where a single view contains
    // no information about terrain just beyond the horizon.
    float weight = smoothstep(.24, .43, normal.z) * smoothstep(.08, .22, sphereDepth);
    weight *= smoothstep(0., .025, min(material.y, 1. - material.y));
    color = vec4(diffuse + emission, opacity * weight);
  }`;

const limbVertex = projection + `
  layout(location=0) in vec3 arc;
  out vec2 radial;
  out float height;
  void main() {
    height = arc.z;
    radial = arc.xy;
    gl_Position = project(center + radial * (907. + height));
  }`;

const limbFragment = `#version 300 es
  precision highp float;
  uniform vec3 sun;
  uniform float opacity, dawn, scaleHeight;
  in vec2 radial;
  in float height;
  out vec4 color;
  void main() {
    // Exponential density integrated along a grazing ray. The lower
    // shell is occluded on the inside of the disc.
    float path = exp2(-abs(height) / scaleHeight);
    float incidence = max(0., dot(radial, sun.xy));
    float scatter = path * incidence * (1. + .75 * dawn);
    scatter *= smoothstep(-85., -20., height) * (1. - smoothstep(110., 190., height));
    float noise = fract(52.982 * fract(dot(gl_FragCoord.xy, vec2(.06711,.00584)))) - .5;
    color = vec4(vec3(.42,.20,.072) * scatter + noise / 255., opacity);
  }`;

const lightsVertex = projection + `
  layout(location=0) in vec4 point;
  uniform float angle, density, high, dawn, opacity;
  out float intensity, trail;
  out vec2 heading;
  void main() {
    float size;
    vec2 p;
    heading = vec2(1.,0.);
    trail = 0.;
    if (point.w > 0.) {
      // Two depth planes, both behind the opaque sphere.
      p = point.xy + vec2(12.*sin(angle), 7.*cos(angle)) * point.w;
      intensity = point.z * smoothstep(911., 965., distance(p,center));
      if (gl_VertexID >= 150) intensity *= high;
      size = 2. + point.z * 3.;
    } else {
      // Elliptical projected orbits. The far arc disappears behind
      // the disc. Integer winds close positions and tangents together.
      // Ships store signed turns. Satellites share a one-turn orbit
      // and use this component for the inclination of their plane.
      bool ship = abs(point.z) > 1.;
      float t = angle * (ship ? point.z : 1.) + point.x;
      vec2 axis = vec2(-point.y, -point.w);
      // Spend longer on the visible arc, with a smooth periodic rate.
      if (!ship) t -= .56 * sin(t);
      vec2 offset = axis * vec2(cos(t), sin(t));
      if (ship) {
        heading = normalize(axis * vec2(-sin(t),cos(t))) * sign(point.z);
        trail = high;
      } else {
        float c = cos(point.z), s = sin(point.z);
        offset = mat2(c, s, -s, c) * offset;
      }
      p = center + offset;
      intensity = mix(1., smoothstep(905.,932.,length(offset)), smoothstep(-.1,.1,sin(t)));
      intensity *= ship ? .82 + .18 * dawn : .91 + .09 * dawn;
      size = ship ? 7. + 20. * trail : 8.5;
    }
    intensity *= opacity;
    gl_PointSize = size * density;
    gl_Position = project(p);
  }`;

const lightsFragment = `#version 300 es
  precision highp float;
  in float intensity, trail;
  in vec2 heading;
  out vec4 color;
  void main() {
    vec2 d = (gl_PointCoord - .5) * (1. + 20. / 7. * trail);
    float core = exp2(-62. * dot(d,d));
    float behind = -dot(d,heading);
    float across = dot(d, vec2(heading.y,-heading.x));
    float tail = trail * smoothstep(0.,.16,behind) * (1.-smoothstep(.12,1.78,behind));
    vec3 blue = vec3(.15,.42,.85) * exp2(-106.*across*across) * tail;
    color = vec4(vec3(core) + blue, intensity);
  }`;

// Build only the visible hemisphere sector and a narrow atmospheric
// strip. Both strips use degenerate triangles to bridge adjacent rows.
function strip(columns, rows, vertex) {
  const data = [];
  for (let y = 0; y < rows; y++) {
    if (y) vertex(data, 0, y / rows);
    for (let x = 0; x <= columns; x++) {
      vertex(data, x / columns, y / rows);
      vertex(data, x / columns, (y + 1) / rows);
    }
    if (y < rows - 1) vertex(data, 1, (y + 1) / rows);
  }
  return new Float32Array(data);
}

function lights() {
  const data = [];
  for (let i = 1; i < 12; i += 2) {
    data.push(i * 2.4 - .42, 942 + (i * 71) % 195, i % 3 ? 2 : -3, -(350 + (i * 139) % 530));
  }

  // Pairs and trios follow three inclined tracks. Small differences
  // in spacing keep the groups legible without drawing orbit lines.
  function satellites(inclination, radius, minor, phase, spacing) {
    for (let group = 0; group < 4; group++) {
      const lead = phase + group * Math.PI / 2;
      for (const gap of spacing) {
        data.push(lead + gap, radius, inclination, -minor);
      }
    }
  }
  satellites(.40, 1005, 350, -.15, [0, .096, .21]);
  satellites(-.30, 1016, 355, -.45, [0, .125]);
  satellites(-.075, 943, 438, -1.49, [0, .073, .156]);

  let seed = 49;
  function random() {
    seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0;
    return seed / 4294967296;
  }
  for (let i = 0; i < 380; i++) {
    data.push(random() * 2000, random() * 1600, .24 + .63 * random(), i % 2 ? 1 : 3);
  }
  return new Float32Array(data);
}

export function createOrbit(gl, program) {
  function mesh(vs, fs, attributes, data, width) {
    const p = program(vs, fs, ["crop", "opacity", ...attributes]);
    p.vao = gl.createVertexArray();
    gl.bindVertexArray(p.vao);
    gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer());
    gl.bufferData(gl.ARRAY_BUFFER, data, gl.STATIC_DRAW);
    gl.enableVertexAttribArray(0);
    gl.vertexAttribPointer(0, width, gl.FLOAT, false, 0, 0);
    p.count = data.length / width;
    return p;
  }
  const planet = mesh(planetVertex, planetFragment, ["sun", "spin", "tilt", "terrain", "dawn"],
    strip(72, 112, (data, u, v) => {
      const lat = (v - .5) * 2.34, lon = u * 1.5;
      data.push(-Math.cos(lat) * Math.cos(lon), Math.sin(lat), Math.cos(lat) * Math.sin(lon));
    }), 3);
  gl.useProgram(planet.handle);
  gl.uniform1i(planet.terrain, 1);
  const limb = mesh(limbVertex, limbFragment, ["sun", "scaleHeight", "dawn"],
    strip(192, 1, (data, u, v) => {
      const lat = (u - .5) * 2.9;
      data.push(-Math.cos(lat), Math.sin(lat), v * 275 - 85);
    }), 3);
  const sparks = mesh(lightsVertex, lightsFragment, ["angle", "density", "high", "dawn"], lights(), 4);
  gl.bindVertexArray(null);

  function bind(p, crop, opacity, dawn) {
    gl.useProgram(p.handle);
    gl.bindVertexArray(p.vao);
    gl.uniform4fv(p.crop, crop);
    gl.uniform1f(p.opacity, opacity);
    gl.uniform1f(p.dawn, dawn);
  }
  return function render(crop, phase, opacity, high, dawn, density) {
    const angle = 2 * Math.PI * phase;
    const spin = -.11 * (1 + Math.sin(angle));
    const tilt = .055 * Math.cos(angle);
    const elevation = .49 + .13 * Math.sin(2 * angle) + .045 * dawn;
    const x = -Math.sin(elevation), y = .13 * Math.cos(angle), z = -Math.cos(elevation);
    gl.enable(gl.BLEND);
    gl.blendFuncSeparate(gl.SRC_ALPHA, gl.ONE_MINUS_SRC_ALPHA, gl.ZERO, gl.ONE);
    bind(planet, crop, opacity, dawn);
    gl.uniform3f(planet.sun, x, y, z);
    gl.uniform2f(planet.tilt, Math.cos(tilt), Math.sin(tilt));
    gl.uniform2f(planet.spin, Math.cos(spin), Math.sin(spin));
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, planet.count);

    gl.blendFuncSeparate(gl.SRC_ALPHA, gl.ONE, gl.ZERO, gl.ONE);
    bind(limb, crop, opacity, dawn);
    gl.uniform3f(limb.sun, x, y, z);
    gl.uniform1f(limb.scaleHeight, 12);
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, limb.count);
    if (high > 0) {
      gl.uniform1f(limb.opacity, .29 * high);
      gl.uniform1f(limb.scaleHeight, 44);
      gl.drawArrays(gl.TRIANGLE_STRIP, 0, limb.count);
    }
    bind(sparks, crop, opacity, dawn);
    gl.uniform1f(sparks.angle, angle);
    gl.uniform1f(sparks.density, density);
    gl.uniform1f(sparks.high, high);
    gl.drawArrays(gl.POINTS, 0, high > 0 ? sparks.count : 150);
    gl.disable(gl.BLEND);
    gl.bindVertexArray(null);
  };
}
