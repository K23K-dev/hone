package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const maxExecutionOutput = 512000

const judgeLabel = "code-practice.judge"

var graderImages = map[string]string{
	"python": "cp-practice-python:3", "javascript": "coding-practice-js:5",
}

type limitError string

func (e limitError) Error() string { return string(e) }

const (
	errTimedOut    = limitError("Execution timed out after 20 seconds.")
	errOutOfMemory = limitError("Execution exceeded its memory limit.")
	errOutputLimit = limitError("Execution output exceeded 512 KB.")
)

var errContainerFailed = errors.New("The execution container failed. Try again shortly.")

type sandbox struct{ docker *client.Client }

func (s *sandbox) prepare(ctx context.Context) bool {
	loggedWait := false

	for {
		if s.removeLeftovers(ctx) == nil {
			return true
		}

		if !loggedWait {
			log.Print("Waiting for Docker and the grader images.")
			loggedWait = true
		}

		select {
		case <-ctx.Done():
			return false
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *sandbox) removeLeftovers(ctx context.Context) error {
	for _, image := range graderImages {
		if _, err := s.docker.ImageInspect(ctx, image); err != nil {
			return err
		}
	}
	listed, err := s.docker.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: make(client.Filters).Add("label", judgeLabel+"=1"),
	})
	if err != nil {
		return err
	}
	for _, item := range listed.Items {
		_, err := s.docker.ContainerRemove(ctx, item.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		if err != nil && !errdefs.IsNotFound(err) {
			return err
		}
	}
	return nil
}

func (s *sandbox) run(ctx context.Context, image string, payload []byte) ([]byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	failed := func(cause error) ([]byte, error) {
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(cause, errOutputLimit):
			return nil, errOutputLimit
		case runCtx.Err() != nil:
			return nil, errTimedOut
		}
		return nil, errContainerFailed
	}

	name := "cp-job-" + rand.Text()
	defer s.remove(name)

	id, stream, err := s.createAndAttach(runCtx, image, name)
	if err != nil {
		return failed(err)
	}
	defer stream.Close()

	stopClosing := context.AfterFunc(runCtx, stream.Close)
	defer stopClosing()

	_, err = s.docker.ContainerStart(runCtx, id, client.ContainerStartOptions{})
	if err != nil {
		return failed(err)
	}

	output, err := exchangeWithGrader(stream, payload)
	if err != nil {
		return failed(err)
	}

	wait := s.docker.ContainerWait(runCtx, id, client.ContainerWaitOptions{
		Condition: container.WaitConditionNotRunning,
	})

	var exit container.WaitResponse
	select {
	case exit = <-wait.Result:
	case err := <-wait.Error:
		return failed(err)
	}

	switch {
	case runCtx.Err() != nil || exit.Error != nil:
		return failed(runCtx.Err())
	case exit.StatusCode == 0:
		return output, nil
	case s.oomKilled(runCtx, id):
		return nil, errOutOfMemory
	default:
		return failed(errContainerFailed)
	}
}

func (s *sandbox) createAndAttach(
	ctx context.Context,
	image, name string,
) (string, *client.ContainerAttachResult, error) {
	setupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	created, err := s.docker.ContainerCreate(setupCtx, executionContainer(image, name))
	if err != nil {
		return "", nil, err
	}

	stream, err := s.docker.ContainerAttach(setupCtx, created.ID, client.ContainerAttachOptions{
		Stream: true,
		Stdin:  true,
		Stdout: true,
		Stderr: true,
	})
	if err != nil {
		return "", nil, err
	}

	return created.ID, &stream, nil
}

func exchangeWithGrader(
	stream *client.ContainerAttachResult,
	payload []byte,
) ([]byte, error) {
	inputSent := make(chan error, 1)

	go func() {
		_, err := io.Copy(stream.Conn, bytes.NewReader(payload))
		if err == nil {
			err = stream.CloseWrite()
		}
		inputSent <- err
	}()

	var stdout cappedBuffer

	_, err := stdcopy.StdCopy(&stdout, io.Discard, stream.Reader)
	if err != nil {
		return nil, err
	}

	if err := <-inputSent; err != nil {
		return nil, err
	}

	return stdout.Bytes(), nil
}

func (s *sandbox) oomKilled(ctx context.Context, id string) bool {
	inspected, err := s.docker.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	return err == nil && inspected.Container.State != nil && inspected.Container.State.OOMKilled
}

func (s *sandbox) remove(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := s.docker.ContainerRemove(ctx, name, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	if err != nil && !errdefs.IsNotFound(err) {
		log.Print("A grading container could not be removed; the next judge start removes it.")
	}
}

func executionContainer(image, name string) client.ContainerCreateOptions {
	const memoryLimit = 1 << 30
	const cpuLimit = 2
	processLimit := int64(256)

	return client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image:        image,
			User:         "65534:65534",
			WorkingDir:   "/work",
			OpenStdin:    true,
			StdinOnce:    true,
			AttachStdin:  true,
			AttachStdout: true,
			AttachStderr: true,
			Env:          []string{"HOME=/work", "TMPDIR=/tmp"},
			Labels:       map[string]string{judgeLabel: "1"},
		},
		HostConfig: &container.HostConfig{
			NetworkMode:    "none",
			ReadonlyRootfs: true,
			CapDrop:        []string{"ALL"},
			SecurityOpt:    []string{"no-new-privileges"},
			LogConfig:      container.LogConfig{Type: "none"},

			Resources: container.Resources{
				Memory:     memoryLimit,
				MemorySwap: memoryLimit,
				NanoCPUs:   cpuLimit * 1_000_000_000,
				PidsLimit:  &processLimit,
			},

			Tmpfs: map[string]string{
				"/work": "rw,nosuid,size=256m,mode=1777",
				"/tmp":  "rw,nosuid,size=128m,mode=1777",
			},
		},
	}
}

type cappedBuffer struct{ bytes.Buffer }

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxExecutionOutput {
		return 0, errOutputLimit
	}
	return b.Buffer.Write(p)
}
