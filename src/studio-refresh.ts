interface StudioRefreshPorts<Overview, Inventory> {
  mounted: () => boolean;
  readOverview: () => Promise<Overview>;
  readInventory: () => Promise<Inventory>;
  overview: (value: Overview) => void;
  inventory: (value: Inventory) => void;
  failed: (cause: unknown) => void;
}

/** Overview polling must not supersede a separate, slower inventory read. */
export function createStudioRefresh<Overview, Inventory>(ports: StudioRefreshPorts<Overview, Inventory>) {
  let overviewEpoch = 0,
    inventoryEpoch = 0;
  return {
    async refresh(includeInventory = false): Promise<void> {
      const overviewGeneration = ++overviewEpoch,
        inventoryGeneration = includeInventory ? ++inventoryEpoch : undefined;
      const overview = ports.readOverview().then(
        (value) => {
          if (ports.mounted() && overviewGeneration === overviewEpoch) ports.overview(value);
        },
        (cause) => {
          if (ports.mounted() && overviewGeneration === overviewEpoch) ports.failed(cause);
          throw cause;
        }
      );
      const inventory = includeInventory
        ? ports.readInventory().then(
            (value) => {
              if (ports.mounted() && inventoryGeneration === inventoryEpoch) ports.inventory(value);
            },
            (cause) => {
              if (ports.mounted() && inventoryGeneration === inventoryEpoch) ports.failed(cause);
              throw cause;
            }
          )
        : undefined;
      await Promise.all([overview, inventory]);
    },
    invalidate() {
      overviewEpoch++;
      inventoryEpoch++;
    }
  };
}
