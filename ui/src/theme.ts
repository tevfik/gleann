// The light or dark look, remembered in the browser.
const KEY = 'gleann-theme';

export function isLightTheme(): boolean {
  return localStorage.getItem(KEY) === 'light';
}

export function setLightTheme(light: boolean) {
  localStorage.setItem(KEY, light ? 'light' : 'dark');
  document.body.classList.toggle('light-theme', light);
}
