/** @type {import("next").NextConfig} */
const config = {
  output: "export",
  // The shared browser libraries use Node ESM specifiers in TypeScript source.
  webpack(config) {
    config.resolve.extensionAlias = { ".js": [".ts", ".tsx", ".js"] };
    return config;
  },
};

export default config;
