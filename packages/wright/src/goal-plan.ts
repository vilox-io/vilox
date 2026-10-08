import {GoalPlanSchema,type GoalPlan} from './model.js';

/** Paths may change; the original obligations and acknowledged prefix may not. */
export function reviseGoalPlan(original:GoalPlan,current:GoalPlan,proposal:unknown,completedIds:readonly string[]):GoalPlan{
  const revised=GoalPlanSchema.parse(proposal);
  if(revised.unresolved.length)throw new Error('Revised plan has unresolved prerequisites');
  for(const obligation of original.subgoals){const replacement=revised.subgoals.find(goal=>goal.id===obligation.id);if(!replacement||replacement.successCriteria!==obligation.successCriteria)throw new Error(`Revision may not remove or weaken frozen success criteria: ${obligation.id}`);}
  for(const [index,id] of completedIds.entries()){
    const next=revised.subgoals[index],previous=current.subgoals.find(goal=>goal.id===id);
    if(!next||!previous||next.id!==id||next.goal!==previous.goal||next.successCriteria!==previous.successCriteria)throw new Error('Revision may not replay or reorder an acknowledged completed prefix');
  }
  return revised;
}
