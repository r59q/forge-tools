import parser from "@typescript-eslint/parser";
import rules from "../../eslint.rules.mjs";

export default [
  { ignores: [".next/", "out/", "next-env.d.ts"] },
  { files: ["**/*.{ts,tsx}"], languageOptions: { parser } },
  { files: ["**/*.{ts,tsx,js,mjs}"], rules },
];
