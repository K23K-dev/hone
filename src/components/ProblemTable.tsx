import { useRouter } from 'next/navigation';
import { memo } from 'react';
import { ActionIcon, Table, Text, UnstyledButton } from '@mantine/core';
import { Circle, CircleCheck, FileText, Star } from 'lucide-react';
import type { Problem, ProgressData } from '@/shared';
import { DIFFICULTY_COLORS } from '@/client/theme';
import classes from './Practice.module.css';

const ProblemTable = memo(function ProblemTable({
  items,
  label,
  progress,
  starred,
  onStar,
}: {
  items: Problem[];
  label: string;
  progress: ProgressData;
  starred: string[];
  onStar: (id: string, value: boolean) => void;
}) {
  const router = useRouter();
  const stars = new Set(starred);
  return (
    <Table highlightOnHover aria-label={label} className={classes.table}>
      <Table.Thead visibleFrom="xs">
        <Table.Tr>
          <Table.Th w={70}>Status</Table.Th>
          <Table.Th w={60}>Star</Table.Th>
          <Table.Th>Problem</Table.Th>
          <Table.Th>Difficulty</Table.Th>
          <Table.Th w={80}>Solution</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {items.map((problem) => {
          const path = '/problems/' + encodeURIComponent(problem.id);
          const solved = Boolean(progress[problem.id]?.solved);
          const isStarred = stars.has(problem.id);
          return (
            <Table.Tr
              key={problem.id}
              style={{ cursor: 'pointer' }}
              onClick={(event) => {
                if (event.target instanceof Element && event.target.closest('button')) return;
                router.push(path);
              }}
            >
              <Table.Td>
                {solved ? (
                  <CircleCheck size={18} color="var(--mantine-color-teal-5)" aria-label="Solved" />
                ) : (
                  <Circle size={17} color="var(--mantine-color-dark-2)" aria-label="Not solved" />
                )}
              </Table.Td>
              <Table.Td>
                <ActionIcon
                  variant="subtle"
                  color={isStarred ? 'yellow' : 'gray'}
                  aria-label={`${isStarred ? 'Unstar' : 'Star'} ${problem.title}`}
                  aria-pressed={isStarred}
                  onClick={() => onStar(problem.id, !isStarred)}
                >
                  <Star size={19} fill={isStarred ? 'currentColor' : 'none'} />
                </ActionIcon>
              </Table.Td>
              <Table.Td>
                <UnstyledButton fw={600} onClick={() => router.push(path)} className={classes.problem}>
                  {problem.title}
                </UnstyledButton>
                <Text hiddenFrom="xs" fz="xs" c={DIFFICULTY_COLORS[problem.difficulty]}>
                  {problem.difficulty}
                </Text>
              </Table.Td>
              <Table.Td visibleFrom="xs">
                <Text span fz="sm" c={DIFFICULTY_COLORS[problem.difficulty]}>
                  {problem.difficulty}
                </Text>
              </Table.Td>
              <Table.Td>
                <ActionIcon
                  variant="subtle"
                  color="gray"
                  aria-label={`View solution for ${problem.title}`}
                  onClick={() => router.push(path + '?tab=solution')}
                >
                  <FileText size={17} />
                </ActionIcon>
              </Table.Td>
            </Table.Tr>
          );
        })}
      </Table.Tbody>
    </Table>
  );
});

export default ProblemTable;
