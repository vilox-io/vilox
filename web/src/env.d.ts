interface Window {
  viloxDesktop?: {
    chooseDirectory(): Promise<string | null>;
    chooseFile(kind: 'request' | 'source' | 'config'): Promise<string | null>;
  };
}
