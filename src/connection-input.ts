import {z} from 'zod';
import {AndroidChannelReconcileInputSchema} from '@vilox/device/integration';
import {WirelessInputSchema} from '@vilox/device/integration';

export const ConnectionStateInputSchema=z.object({id:z.string().regex(/^[A-Za-z0-9_-]+$/)}).strict();
export const ConnectionReconcileInputSchema=AndroidChannelReconcileInputSchema.extend({...ConnectionStateInputSchema.shape,wirelessAddress:WirelessInputSchema.shape.address}).strict();
