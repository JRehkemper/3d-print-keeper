// viewer.js — the interactive 3D preview (issue 69): progressive
// enhancement on the model detail page. Each [data-viewer] container
// carries data-mesh-url — the STL's download endpoint — and renders the
// target version's static preview image (issue 68) as its loading state
// and fallback. This script is a module: it pulls the vendored Three.js
// ES modules in via dynamic imports — only on pages that actually have
// a viewer — parses the mesh, and replaces the static image with a
// canvas the user can rotate (drag) and zoom (scroll).
//
// Failure is contained by construction: no JS, a library that fails to
// load, no WebGL, a fetch error, or a broken mesh all leave the static
// preview in place. The canvas is only created after the mesh parsed,
// so there is never a blank canvas (GUIDELINES: pages degrade
// gracefully without JS).

const containers = document.querySelectorAll("[data-viewer]");

if (containers.length > 0) {
	let THREE, STLLoader, OrbitControls;
	try {
		THREE = await import("/static/vendor/three/three.module.js");
		STLLoader = (await import("/static/vendor/three/addons/STLLoader.js")).STLLoader;
		OrbitControls = (await import("/static/vendor/three/addons/OrbitControls.js")).OrbitControls;
	} catch (err) {
		console.warn("viewer: Three.js failed to load; keeping the static preview.", err);
	}
	if (THREE) {
		for (const el of containers) {
			await initViewer(el, THREE, STLLoader, OrbitControls);
		}
	}
}

// initViewer fetches the container's mesh and, when it parses, builds
// the scene around it: the geometry centered at the origin, a camera
// framed to the mesh's size, one directional light plus ambient fill,
// and orbit controls. The canvas is appended only at the end, so a
// failure anywhere above leaves the container's static preview image —
// and nothing else — in place.
async function initViewer(el, THREE, STLLoader, OrbitControls) {
	const meshURL = el.dataset.meshUrl;
	const fallback = el.querySelector("img");
	try {
		const resp = await fetch(meshURL);
		if (!resp.ok) {
			throw new Error("download " + meshURL + ": HTTP " + resp.status);
		}
		const geometry = new STLLoader().parse(await resp.arrayBuffer());

		// Frame the mesh: bounding box to the origin, camera distance
		// from the mesh's largest dimension. A degenerate mesh (no
		// triangles, or a non-finite box) is treated as a failure —
		// the fallback image is the honest answer to "we can't render
		// this".
		geometry.computeBoundingBox();
		const box = geometry.boundingBox;
		const size = new THREE.Vector3();
		box.getSize(size);
		const maxDim = Math.max(size.x, size.y, size.z);
		if (!(maxDim > 0) || !Number.isFinite(maxDim)) {
			throw new Error("mesh has no extent");
		}
		const center = new THREE.Vector3();
		box.getCenter(center);
		geometry.translate(-center.x, -center.y, -center.z);

		const canvas = document.createElement("canvas");
		el.appendChild(canvas);
		const width = canvas.clientWidth || 320;
		const height = canvas.clientHeight || 240;
		const renderer = new THREE.WebGLRenderer({ canvas, antialias: true });
		renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2));
		renderer.setSize(width, height, false);

		const scene = new THREE.Scene();
		const mesh = new THREE.Mesh(geometry, new THREE.MeshPhongMaterial({ color: 0xb0b0b0 }));
		scene.add(mesh);
		const light = new THREE.DirectionalLight(0xffffff, 2.5);
		light.position.set(maxDim, maxDim * 2, maxDim * 1.5);
		scene.add(light);
		scene.add(new THREE.AmbientLight(0xffffff, 0.6));

		const camera = new THREE.PerspectiveCamera(45, width / height, maxDim / 100, maxDim * 100);
		const distance = (maxDim / 2) / Math.tan(THREE.MathUtils.degToRad(camera.fov / 2)) * 1.3;
		camera.position.set(1, 0.7, 1).normalize().multiplyScalar(distance);

		const controls = new OrbitControls(camera, canvas);
		function render() {
			renderer.render(scene, camera);
		}
		controls.addEventListener("change", render);
		window.addEventListener("resize", () => {
			const w = canvas.clientWidth || 320;
			const h = canvas.clientHeight || 240;
			renderer.setSize(w, h, false);
			camera.aspect = w / h;
			camera.updateProjectionMatrix();
			render();
		});

		// The scene background follows the OS theme (issue 74): the
		// light theme keeps the white backdrop, the dark theme paints
		// the dark surface color the canvas sits on (mirroring
		// app.css's --surface). The listener re-paints and re-renders
		// when the preference changes while the page is open.
		const themeQuery = window.matchMedia("(prefers-color-scheme: dark)");
		function applyTheme() {
			scene.background = new THREE.Color(themeQuery.matches ? 0x171f2b : 0xffffff);
			render();
		}
		themeQuery.addEventListener("change", applyTheme);
		applyTheme();

		// The canvas is up: the static preview served its purpose.
		if (fallback) {
			fallback.hidden = true;
		}
	} catch (err) {
		console.warn("viewer: could not render the mesh at " + meshURL + "; keeping the static preview.", err);
	}
}
