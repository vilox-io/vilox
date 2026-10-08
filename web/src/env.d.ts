interface Window {
  velaDesktop?: {
    chooseDirectory(): Promise<string | null>;
    chooseFile(kind: 'request' | 'source' | 'config'): Promise<string | null>;
  };
}
