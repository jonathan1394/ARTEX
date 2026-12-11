import packageJson from "../../package.json";

const currentYear = new Date().getFullYear();

export const APP_CONFIG = {
  name: "ARTEX",
  version: packageJson.version,
  copyright: `© ${currentYear}, ARTEX.`,
  meta: {
    title: "ARTEX: Consola autónoma de pruebas de penetración",
    description: "Consola del sistema autónomo de pruebas de penetración impulsado por LLM",
  },
};
