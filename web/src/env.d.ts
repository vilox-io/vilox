interface Window {
  velaDesktop?: {
    chooseDirectory(): Promise<string | null>;
    chooseFile(kind: 'request' | 'source'): Promise<string | null>;
  };
}
