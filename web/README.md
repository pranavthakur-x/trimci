# TrimCI web

The [root setup guide](../README.md) covers the Go API, sample workspace, AI provider and GitHub App.

Run `npm ci` and `npm run dev` in this directory with the API running. `TRIMCI_API_URL` defaults to `http://127.0.0.1:8080`. Use the Next.js server for the full product experience.

## Browser checks

- On `/` change the run count and open the example. The same inputs and estimate should appear in `/audit`.
- Apply a fix, recheck the price, download, undo, and try a malformed workflow. Changing the YAML or assumptions should clear all prior results.
- On `/compare` swap the examples and compare again. The sign should reverse. A self-hosted runner with no configured rate should produce an incomplete comparison.
- On `/app` switch the chart between cost and minutes, then open a finding and inspect the evidence. When real repositories are present, the sample view stays separate.
- Recheck the keyboard command menu, phone layout, sign-in and disabled integration states. Use `npm run lint` and `npm run build` before shipping.

## Illustration

[alpine.webp](public/alpine.webp) is the original homepage and sidebar artwork. It was generated with the built-in imagegen tool in text-to-image mode, then encoded as WebP. All branding, typography, code and controls are rendered by the app.

<details>
<summary>Generation prompt</summary>

Use case: illustration-story. Generate one finished ultra-wide panoramic 2.8:1 landscape website background illustration, cinematic pixel art of a sunlit alpine railway passing through a mountain valley on a perfect spring morning. Original, sophisticated, sharply art directed 16-bit pixel art. Beautiful cohesive large clearly visible pixel clusters and stair-step edges, restrained dithering, crisp silhouettes, no soft painting. WIDE panorama. Sky gently graduates from very pale powder blue at top to warm ivory white at the horizon. The UPPER HALF and the CENTER are almost entirely peaceful, bright, empty pale sky suitable for dark typography to be overlaid later. Small white pixel clouds drift in from the far left and right, a few tiny birds off center. From the outer edges, jagged majestic snow-capped blue peaks and sunlit evergreen mountain ridges descend in many layers of atmospheric blues into the misty valley at center. The mountains are high on the SIDES only, low and far in the middle. Deep blue spruce trees, vivid moss-green sunlit grassy slopes, wildflowers, shadowy forest-green rocks frame left and right edges. Key detail on the LEFT, a charming miniature vivid red-orange electric passenger train with cream windows travels right across an old stone arch railway viaduct, set against pale mountains. It is a small accent clearly visible in profile at about 16% from left edge and 67% down the frame. On the right a tiny remote red roof chalet perched among alpine firs, and a little white waterfall. A sliver of pale turquoise lake at the bottom of the valley. Layered mountain greens and blues reminiscent of a gorgeous nostalgic adventure game. Keep the overall picture airy and light with a few vibrant colors. Full bleed. Absolutely no text, no letters or symbols, no logos, no UI, no frame, no characters, no watermark.

</details>
